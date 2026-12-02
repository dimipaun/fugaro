# One provider key per provider: implementation plan

**Status: plan only. Nothing is implemented and no task is approved; each task needs the owner's explicit go by name.** It builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where the two disagree.

The answers that shaped it (2026-12-02): any repository of the project may use the project entry, limited by the published policy, `allow_data_to` included (D3670, not the recommendation; amended by review round 1); the entry is `provider-key--<provider>` (D3671); a per-repository entry is kept only where its value differs, the reader prefers it and falls back to the project's, and `update` deletes only entries it proved equal (D3672); the Anthropic `--project` entries collapse into `anthropic-api-key` where equal (D3673); D3008 is amended (D3674). D3676 (what `update` writes when no project container holds the key): the most common value per-repository entries hold, compared in memory and never printed; equal entries collapse, differing ones are kept as overrides and named in one line, and a tie writes nothing and says so (the owner's answer, not the recommendation; the tie rule is a resolution the owner may revisit). A repository whose key differs keeps its override, which the reader prefers. D3675 is withdrawn.

## 1. Conventions every task follows

Point, don't restate: `CLAUDE.md`; `.claude/rules/credentials-service.md` (every task under `internal/credsvc`, `internal/cli/creds.go`, `SECURITY.md`): independent review, one audit line per refusal, no value in a log, audit line or error, no secret-shaped literal in a test, `fugaro creds set` never run by an agent.

- **Always:** a test per acceptance line that fails first; `update` writes before it deletes and reads back; one line per skip naming its real cause; a repeat `update` changes nothing; docs change with their pinned tests.
- **Ask first:** any field added to the bundle beyond the entry's three facts; any change to who may write the bundle.
- **Never:** run `fugaro creds set`; print, hash or prefix a value; add a prompt or a flag; edit `.github/workflows/`; delete an entry `update` has not proved equal.

## 2. Global constraints and review focus

| Input or failure | Pinned by |
| --- | --- |
| A provider call is refused `provider_not_allowed` when no allow-list is published, the providers block names no such provider, the model is not in `provider.Models`, or `provider.AllowsData(<repository of id.Slug>)` does not hold, each before the bundle read, one audit line, no value (F14, F15) | PK5 |
| A repository entry overrides the project's; absent, the project's serves; neither: `provider_not_served` | PK1 |
| A provider named `project` is refused by the name rule | PK1 |
| An old service reading a document with the new family refuses it whole, so no writer writes it before the service that reads it is deployed: `projectProviderEntrySince` and the `bundleReaderRequirement` list (F6, F18) | PK2, PK3 |
| `update` never deletes the last entry that serves a repository, judged by the route's own predicate, with the project entry read back first (T1, M3) | PK3 |
| The copy no longer re-creates an equal repository entry; a repeat `update` changes nothing (F16) | PK3, E1 |
| `ProviderKeysServed` stays on for a repository the project entry serves, after the collapse (F7) | PK6 |
| No value reaches output, log, audit line or error, including the equality comparison (F9) | PK1, PK3 |

## 3. Slices and tasks

**Slice A: the service.** PK1. **Slice B: the route, the readers and the documents**, side by side once PK1 has merged: PK5, PK4, PK6; then **the writers** PK2. **Slice C: the convergence** PK3 and the end-to-end test E1.

### PK1: the service reads the project entry
- Acceptance: `ProjectProviderKey(provider)` builds `provider-key--<provider>` and `ProjectProviderByKey` reads it back, outside `config.ClaudeAccountNameRE` and every existing family, refusing a provider named `project` (`config.ProviderKeyAccount`); the loader and `schemas/creds-bundle.schema.json` accept it (key, base_url, auth, each held to the existing provider entry's rules); `ResolveProviderKey(b, slug, provider)` answers the repository's entry, else the project's, else none; the cascade readers (`internal/credsvc/cascade.go` `ownNamedEntries`, `ownNamedEntry`) read through it; `provider_not_served` means neither exists; the contract document says what the writers, readers and `update` may rely on.
- Files: `internal/credsvc/provider_project_wire.go` (new), `internal/credsvc/bundle.go`, `internal/credsvc/cascade.go`, `internal/credsvc/provider_wire_bundle.go`, `schemas/creds-bundle.schema.json`, `internal/credsvc/bundle_project_provider_test.go` (new), `docs/one-provider-key/contract-project-entry.md` (new). (Seven: the task is large and is reviewed as one, because the name, the loader and the resolver are one change.)
- Interfaces: consumes `RepoCredentialKey`, `ProviderKeyEntry` (D3670, D3671, D3672); produces the name rule, the loader and `ResolveProviderKey`.
- Tests: `TestAProjectEntryNameIsInjective`, `TestAProjectEntryIsNeverAnAccountOrAnAnthropicKeyName` (adds a provider named `project`), `TestTheProjectEntryServesARepositoryWithNoEntry`, `TestARepositoryEntryOverridesTheProjectEntry`, `TestNeitherEntryIsProviderNotServed`, `TestAWorstCaseBundleStillFits`.
- Command: `go test ./internal/credsvc/ -run 'TestAProjectEntry|TestTheProjectEntry|TestARepositoryEntry|TestNeitherEntry|TestAWorstCase' -count=1`
- Red step: the repository with no entry is refused today and the name rule is absent.
- Depends on: none.
- Commit: `credsvc: serve the project's provider entry where a repository has none`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

### PK2: the project-wide writers write the one entry
- Acceptance: `fugaro creds set` of a provider key (`creds.go:908`), project-scope `secrets set` of a model provider's secret (`secrets.go:1857`, `:1877`) and `accounts add --type openrouter` (`accounts_add_converge.go:175`) write `provider-key--<provider>` once, behind `projectProviderEntrySince` and with the family added to the `bundleReaderRequirement` list (`creds.go:812–815`); **repository-scope `secrets set` (`secrets.go:1035`) keeps writing the repository entry**; an open provider (`allow_data_to` absent or `"*"`) goes from serving nobody to serving every policy-admitted repository, which D3670 covers; a rotation is one write and says in one line which repositories still hold their own entry (F19); `creds ls`'s own reader (`creds.go:2372`) reads through the resolver.
- Files: `internal/cli/creds.go`, `internal/cli/secrets.go`, `internal/cli/accounts_add_converge.go`, `internal/cli/recipes_skew.go`, `internal/cli/creds_project_provider_test.go` (new).
- Interfaces: consumes PK1's name rule; produces the written entry.
- Tests: `TestSetOfAProviderKeyWritesTheProjectEntryOnce`, `TestARepositoryScopeSecretKeepsItsRepositoryEntry`, `TestTheProjectEntryIsRefusedForAServiceBelowItsRelease`, `TestARotationNamesTheOverridesThatRemain`.
- Command: `go test ./internal/cli/ -run 'TestSetOfAProviderKey|TestARepositoryScopeSecret|TestTheProjectEntryIsRefused|TestARotationNames' -count=1`
- Red step: today's writer writes one entry per repository.
- Depends on: PK1 (the name rule and the loader the written document must pass), PK5 (the route that bounds the entry must merge before a writer writes it).
- Commit: `creds: a project-wide provider key is written once, for the project`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none (an agent never runs `creds set`).

### PK4: the contract and the sibling documents say the new rule
- Acceptance: `docs/keys-through-service/contract-provider.md` and `reconciliation.md` carry a dated note that D3008 is amended by D3674; `website/test/security.mjs` and the Docs tests pass.
- Files: `docs/keys-through-service/contract-provider.md`, `docs/keys-through-service/reconciliation.md`.
- Interfaces: consumes PK1's contract document; produces none.
- Tests: the Docs tests and `website/test/security.mjs`.
- Command: `go test ./internal/cli/ -run Docs -count=1` and, in `website/`, `node test/security.mjs`
- Red step: a note naming D3674 is not on the page.
- Depends on: PK1 (the contract document).
- Commit: `docs: D3008 is amended by one-provider-key (D3674)`
- Reviewer tier: standard.
- Owner-run: none.

### PK5: the route's gate and the access sentence
- Acceptance: before the bundle read, the provider route refuses `provider_not_allowed` unless the policy's allow-list holds and `provider.AllowsData(<repository of id.Slug>)` holds (the run's slug resolved with `canonicalOfSlug(shared.AllowRepos, id.Slug)`, `internal/credsvc/workspace.go:856`, the provider segment dropped, a slug not found in `AllowRepos` refused; never `task.Slug`); an open provider (absent or `"*"` `allow_data_to`), which serves nobody today (`providerKeyNoReposRefusal`), now serves every policy-admitted repository, which D3670 covers; the account path is unchanged, already bound by admissions (`internal/projectpolicy/accounts.go:575`, `repoAccountCovers`); each refusal writes one audit line and no value; the project entry is not read before them. `SECURITY.md` says the provider key is the project's, bounded by the allow-list and `allow_data_to`; `website/content/security.md` regenerated (`go run ./internal/clidoc`).
- Files: `internal/credsvc/forward.go`, `internal/credsvc/forward_project_provider_test.go` (new), `SECURITY.md`, `website/content/security.md`.
- Interfaces: consumes PK1's resolver.
- Tests: `TestTheProjectEntryIsNotReadWithoutAnAllowList`, `TestTheProjectEntryIsNotReadForAProviderTheBlockDoesNotName`, `TestTheProjectEntryIsNotReadForAModelOutsideTheList`, `TestTheProjectEntryIsNotReadForARepositoryOutsideAllowDataTo`, plus the Docs tests and `website/test/security.mjs`.
- Command: `go test ./internal/credsvc/ -run 'TestTheProjectEntryIsNotRead' -count=1` and `go test ./internal/cli/ -run Docs -count=1`
- Red step: with the reader stubbed to serve, a repository outside `allow_data_to` is served today; a slug not in `AllowRepos` is refused.
- Depends on: PK1 (the behaviour it gates, kept).
- Commit: `credsvc: allow_data_to bounds the project entry`
- Reviewer tier: opus, mandatory independent review (`SECURITY.md`, the route).
- Owner-run: none.

### PK6: the CLI's readers see the project entry
- Acceptance: `doctor` (`doctor_routing.go:276`), the workspace share (`workspace_share.go:59`, `:81`) and the credentials listing (`init_credentials.go:460` into `ProviderKeysServed`) read through the resolver; `ProviderKeysServed` stays on for a repository the project entry serves.
- Files: `internal/cli/doctor_routing.go`, `internal/cli/workspace_share.go`, `internal/cli/init_credentials.go`, `internal/cli/provider_readers_project_test.go` (new).
- Interfaces: consumes PK1's resolver.
- Tests: `TestProviderKeysServedStaysOnAfterTheCollapse`, `TestDoctorSeesAProjectEntry`, `TestTheWorkspaceShareSeesAProjectEntry`.
- Command: `go test ./internal/cli/ -run 'TestProviderKeysServedStaysOn|TestDoctorSeesAProjectEntry|TestTheWorkspaceShareSees' -count=1`
- Red step: with only a project entry, each reader answers "no entry".
- Depends on: PK1 (the resolver).
- Commit: `cli: the readers of a provider entry see the project's`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

### PK3: update converges the bundle
- Acceptance: `update` writes the project entry from the project container and a repository entry only where the repository's own container holds a different value (it no longer re-creates an equal entry); it reads the project entry back, compares each repository entry and each `…--anthropic-api-key--project` entry in memory, deletes only equal ones, keeps differing ones with one line naming the repository and why, prints no value; it never deletes the last serving entry, judged by the route's own predicate; it honours `projectProviderEntrySince`; it is ordered with KS15's release of the containers (`update_delete_keys.go`) and never reads a deleted container; when no container holds the project key it writes the value most per-repository entries hold, compared in memory and never printed, collapses the equal ones, keeps the differing ones as overrides named in one line, and on a tie (no strict majority) writes nothing and names the tie in one line; the last-serving-entry proof names the cascade's own predicate for the Anthropic half (`ownKeyBeforeTheProjects`, `internal/credsvc/cascade.go:443`, and `ProjectSecretReaches`, `internal/credsvc/accounts.go:553–561`); a repeat changes nothing.
- Files: `internal/cli/update_keys.go`, `internal/cli/update_delete_keys.go`, `internal/cli/update_project_provider_test.go` (new).
- Interfaces: consumes PK2's writer, PK1's resolver and the route's predicate (PK5).
- Tests: `TestUpdateCollapsesEqualProviderEntriesIntoTheProjectEntry`, `TestUpdateKeepsADifferingEntryAndSaysWhy`, `TestUpdateNeverDeletesTheLastServingEntry`, `TestTheCopyDoesNotRecreateADeletedEqualEntry`, `TestARepeatUpdateChangesNothing`, `TestUpdateWritesTheMostCommonValueAndNamesTheOverrides`, `TestATieWritesNothingAndNamesIt`, `TestTheLastServingProofUsesTheCascadesPredicateForTheAnthropicHalf`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCollapses|TestUpdateKeepsADiffering|TestUpdateNeverDeletes|TestTheCopyDoesNotRecreate|TestARepeatUpdate|TestUpdateWritesTheMostCommon|TestATie|TestTheLastServingProof' -count=1`
- Red step: today's copy re-creates the deleted entry on the next update.
- Depends on: PK1 (the service must read the entry before `update` deletes another), PK2 (the writer), PK5 (the route's predicate), PK6 (the readers).
- Commit: `update: collapse equal provider entries into the project's`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

### E1: end to end
- Acceptance: an installation at the previous shape (four repository OpenRouter entries, one `--project` Anthropic entry, equal values) reaches the new shape with `fugaro update` alone and a run's provider call is served from the project entry; a differing entry survives and is reported; a second update changes nothing. The release note's `### For operators` reads "run `fugaro update`" if `docs/releases/` has that file.
- Files: `internal/cli/one_provider_key_end_to_end_test.go` (new).
- Interfaces: consumes PK1, PK2, PK3.
- Tests: `TestAnInstallationAtThePreviousShapeConverges`.
- Command: `go test ./internal/cli/ -run 'TestAnInstallationAtThePreviousShapeConverges' -count=1`
- Red step: with PK3 reverted the installation does not converge.
- Depends on: PK3 (the convergence), PK4 (the notes), PK5 (the gate), PK6 (the readers).
- Commit: `cli: an installation at the previous provider-key shape converges with update`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

## 4. Parallel execution

Edges, all kept (each carries behaviour): PK4, PK5, PK6 after PK1; **PK2 after PK1 and PK5** (the writer must not write the entry before the route that bounds it has merged); PK3 after PK1, PK2, PK5 and PK6; E1 after PK3, PK4, PK5, PK6.

| Level | Tasks |
| --- | --- |
| 0 | PK1 |
| 1 | PK4, PK5, PK6 |
| 2 | PK2 |
| 3 | PK3 |
| 4 | E1 |

Critical path: PK1 → PK5 → PK2 → PK3 → E1 (five sequential runs; PK4 and PK6 run beside PK5).

| File | Writer |
| --- | --- |
| `internal/credsvc/bundle.go`, `cascade.go`, `provider_wire_bundle.go`, `provider_project_wire.go` | PK1 only |
| `internal/cli/creds.go` | PK2 only (the write path at 908, the guard list at 812–815 and the reader at 2372) |
| `internal/cli/secrets.go`, `accounts_add_converge.go`, `recipes_skew.go` | PK2 only |
| `internal/credsvc/forward.go`, `SECURITY.md`, `website/content/security.md` | PK5 only |
| `docs/keys-through-service/*` | PK4 only |
| `internal/cli/doctor_routing.go`, `workspace_share.go`, `init_credentials.go` | PK6 only |
| `internal/cli/update_keys.go`, `update_delete_keys.go` | PK3 only |

No level holds two writers of one file.

## 5. The dependencies broken and kept

None broken. The contract-first pass was run and reverted: with a contract task C1 (the name rule and a stub accessor) between PK1 and the writers, `fugaro plan graph` reported the decoupling as no gain (weight 7 before, 7.5 after, `improves: false`), because the contract is as large as the part of PK1 it separates. Not decoupled; `planning.decoupling` was on. Kept, with reasons: PK2 after PK1 (the writer must pass the loader), PK4 after PK1 (it cites PK1's contract document), PK5 after PK1 (it gates PK1's behaviour), PK6 after PK1 (the resolver), PK3 after PK1, PK2, PK5, PK6 (behaviour).

## 6. The estimate

`fugaro plan graph` printed no estimate line for this plan on this machine (its output holds the graph, the levels and the critical path of 4 only), so none is quoted. It would be informational and reserve no budget.

## 7. Checks the plan takes

None reserved. A live check that `update` converges an installation holding real equal and differing entries is the owner's after the release (`fugaro update`, then `fugaro creds ls` in the owner's own terminal), and a new live check number is taken from the checklist's block only if the owner asks for one.

## 8. After-deploy steps

None beyond "run `fugaro update`". The release notes' `### For operators` says so, in the release's own file, if `docs/releases/` has one.

## Considered and declined

- A per-repository deny list on the project entry (D3675, withdrawn): `allow_data_to` is the existing per-repository tool.
- A contract task C1 for the name rule and accessor: tried, no gain on the graph (section 5).
- Reusing the single `provider-key--project` entry for every provider (U1): its capacity for several providers is unverified, and one entry per provider is the owner's ruling (D3671).
