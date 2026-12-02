# One provider key per provider: implementation plan

**Status: plan only. Nothing is implemented and no task is approved; each task needs the owner's explicit go by name.** It builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins where the two disagree.

The answers that shaped it (2026-12-02): any repository of the project may use the project entry, limited only by the published allow-list (D3670, not the recommendation); the entry is `provider-key--<provider>` (D3671); a per-repository entry is kept only where its value differs, the reader prefers it and falls back to the project's, and `update` deletes only entries it proved equal (D3672); the Anthropic `--project` entries collapse into `anthropic-api-key` where equal (D3673); D3008 is amended (D3674). D3675 (a per-repository deny) is open and is not planned.

## 1. Conventions every task follows

Point, don't restate: `CLAUDE.md`; `.claude/rules/credentials-service.md` (every task under `internal/credsvc`, `internal/cli/creds.go`, `SECURITY.md`): independent review, one audit line per refusal, no value in a log, audit line or error, no secret-shaped literal in a test, `fugaro creds set` never run by an agent.

- **Always:** a test per acceptance line that fails first; `update` writes before it deletes and reads back; one line per skip naming its real cause; a repeat `update` changes nothing; docs change with their pinned tests.
- **Ask first:** any field added to the bundle beyond the entry's three facts (D3675's deny list); any change to who may write the bundle.
- **Never:** run `fugaro creds set`; print, hash or prefix a value; add a prompt or a flag; edit `.github/workflows/`; delete an entry `update` has not proved equal.

## 2. Global constraints and review focus

| Input or failure | Pinned by |
| --- | --- |
| A provider call is refused `provider_not_allowed` when no allow-list is published, the providers block names no such provider, or the model is not in `provider.Models`, one audit line each; the project entry is read only after those pass (F14, F15) | PK5 |
| A repository entry overrides the project's; absent, the project's serves; neither: `provider_not_served` | PK1 |
| An old service reading a document with the new family refuses it whole, so no writer writes it before the service that reads it is deployed (F6) | PK2, PK3 |
| `update` never deletes the last entry that serves a repository: the project entry is written and read back first (T1b) | PK3 |
| No value reaches output, log, audit line or error, including the equality comparison (F9) | PK1, PK3 |
| A name that collides with another family or an account is refused, naming the field (F5) | PK1 |

## 3. Slices and tasks

**Slice A: the service.** PK1 (it also writes the contract document the rest cite). **Slice B: the writers, the documents and the pins**, side by side once PK1 has merged: PK2, PK4, PK5. **Slice C: the convergence** PK3 and the end-to-end test E1.

### PK1: the service reads the project entry
- Acceptance: `ProjectProviderKey(provider)` builds `provider-key--<provider>` and `ProjectProviderByKey` reads it back, outside `config.ClaudeAccountNameRE` and every existing family; the loader and `schemas/creds-bundle.schema.json` accept it (key, base_url, auth, each held to the existing provider entry's rules); `ResolveProviderKey(b, slug, provider)` answers the repository's entry, else the project's, else none; the provider route serves through it, and `provider_not_served` means neither exists; the contract document says what the writers and `update` may rely on.
- Files: `internal/credsvc/provider_project_wire.go` (new), `internal/credsvc/bundle.go`, `internal/credsvc/provider_wire_bundle.go`, `schemas/creds-bundle.schema.json`, `internal/credsvc/bundle_project_provider_test.go` (new), `docs/one-provider-key/contract-project-entry.md` (new).
- Interfaces: consumes `RepoCredentialKey`, `ProviderKeyEntry` (D3670, D3671, D3672); produces the name rule, the loader and `ResolveProviderKey`.
- Tests: `TestAProjectEntryNameIsInjective`, `TestAProjectEntryIsNeverAnAccountOrAnAnthropicKeyName`, `TestTheProjectEntryServesARepositoryWithNoEntry`, `TestARepositoryEntryOverridesTheProjectEntry`, `TestNeitherEntryIsProviderNotServed`, `TestAWorstCaseBundleStillFits`.
- Command: `go test ./internal/credsvc/ -run 'TestAProjectEntry|TestTheProjectEntry|TestARepositoryEntry|TestNeitherEntry|TestAWorstCase' -count=1`
- Red step: the repository with no entry is refused today and the name rule is absent.
- Depends on: none.
- Commit: `credsvc: serve the project's provider entry where a repository has none`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

### PK2: the writers write the one entry
- Acceptance: `fugaro creds set` of a provider key, setup's `init` write, `accounts add --type openrouter` and `secrets set` of a provider's secret write `provider-key--<provider>` once (no repository list), behind the reader-version guard (`projectProviderEntrySince`), and a rotation is one write.
- Files: `internal/cli/creds.go`, `internal/cli/init_credentials.go`, `internal/cli/recipes_skew.go`, `internal/cli/creds_project_provider_test.go` (new).
- Interfaces: consumes PK1's name rule; produces the written entry.
- Tests: `TestSetOfAProviderKeyWritesTheProjectEntryOnce`, `TestTheProjectEntryIsRefusedForAServiceBelowItsRelease`.
- Command: `go test ./internal/cli/ -run 'TestSetOfAProviderKey|TestTheProjectEntryIsRefused' -count=1`
- Red step: today's writer writes one entry per repository.
- Depends on: PK1 (the name rule and the loader the written document must pass).
- Commit: `creds: a provider key is written once, for the project`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none (an agent never runs `creds set`).

### PK4: the documents say the new rule
- Acceptance: `SECURITY.md` states that a provider key is the project's and the allow-list bounds it; `website/content/security.md` regenerated; `docs/keys-through-service/contract-provider.md` and `reconciliation.md` carry a dated note that D3008 is amended by D3674.
- Files: `SECURITY.md`, `website/content/security.md`, `docs/keys-through-service/contract-provider.md`, `docs/keys-through-service/reconciliation.md`.
- Interfaces: consumes PK1's contract document; produces none.
- Tests: the Docs tests and the security page test.
- Command: `go run ./internal/clidoc && go test ./internal/cli/ -run Docs -count=1`
- Red step: the security sentence's pinned test fails on the old wording.
- Depends on: PK1 (the contract document).
- Commit: `docs: a provider key belongs to the project (D3674)`
- Reviewer tier: opus, mandatory independent review (`SECURITY.md`).
- Owner-run: none.

### PK5: the allow-list guarantees, pinned
- Acceptance: the three refusals of F14(3) hold with the project entry present, each with its one audit line and no value, and the project entry is not read before them.
- Files: `internal/credsvc/forward_project_provider_test.go` (new).
- Interfaces: consumes PK1's reader.
- Tests: `TestTheProjectEntryIsNotReadWithoutAnAllowList`, `TestTheProjectEntryIsNotReadForAProviderTheBlockDoesNotName`, `TestTheProjectEntryIsNotReadForAModelOutsideTheList`.
- Command: `go test ./internal/credsvc/ -run 'TestTheProjectEntryIsNotRead' -count=1`
- Red step: with the reader stubbed to serve, the order test fails if the read comes first.
- Depends on: PK1 (the behaviour it pins, kept).
- Commit: `credsvc: pin that the allow-list bounds the project entry`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

### PK3: update converges the bundle
- Acceptance: `update` writes the project entry from the copy, reads it back, compares each repository entry and each `…--anthropic-api-key--project` entry to it in memory, deletes only equal ones, keeps differing ones with one line naming the repository and why, prints no value, and a repeat changes nothing.
- Files: `internal/cli/update_keys.go`, `internal/cli/update_delete_keys.go`, `internal/cli/update_project_provider_test.go` (new).
- Interfaces: consumes PK2's writer and PK1's reader behaviour.
- Tests: `TestUpdateCollapsesEqualProviderEntriesIntoTheProjectEntry`, `TestUpdateKeepsADifferingEntryAndSaysWhy`, `TestUpdateNeverDeletesTheLastServingEntry`, `TestARepeatUpdateChangesNothing`.
- Command: `go test ./internal/cli/ -run 'TestUpdateCollapses|TestUpdateKeepsADiffering|TestUpdateNeverDeletes|TestARepeatUpdate' -count=1`
- Red step: today's update writes per-repository entries only.
- Depends on: PK1 (the deployed service must read the project entry before an entry is deleted: behaviour, kept), PK2 (the writer).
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
- Depends on: PK3 (the convergence), PK4 (the documents' pinned wording), PK5 (the guarantees).
- Commit: `cli: an installation at the previous provider-key shape converges with update`
- Reviewer tier: opus, mandatory independent review.
- Owner-run: none.

## 4. Parallel execution

Edges, all kept (each carries behaviour): PK2, PK4, PK5 after PK1 (the name rule and loader, the contract text, the behaviour pinned); PK3 after PK1 (the service must read the entry before `update` deletes another) and PK2 (the writer); E1 after PK3, PK4, PK5.

| Level | Tasks |
| --- | --- |
| 0 | PK1 |
| 1 | PK2, PK4, PK5 |
| 2 | PK3 |
| 3 | E1 |

Critical path: PK1 → PK2 → PK3 → E1 (four sequential runs; PK4 and PK5 run beside PK2).

| File | Writer |
| --- | --- |
| `internal/credsvc/bundle.go`, `provider_wire_bundle.go`, `provider_project_wire.go` | PK1 only |
| `internal/cli/creds.go`, `init_credentials.go`, `recipes_skew.go` | PK2 only |
| `internal/cli/update_keys.go`, `update_delete_keys.go` | PK3 only |
| `SECURITY.md`, `website/content/security.md`, `docs/keys-through-service/*` | PK4 only |
| `internal/credsvc/forward_project_provider_test.go` | PK5 only |

## 5. The dependencies broken and kept

None broken. The contract-first pass was run and reverted: with a contract task C1 (the name rule and a stub accessor) between PK1 and the writers, `fugaro plan graph` reported the decoupling as no gain (weight 7 before, 7.5 after, `improves: false`), because the contract is as large as the part of PK1 it separates. Not decoupled; `planning.decoupling` was on. Kept, with reasons: PK2 after PK1 (the writer must pass the loader), PK4 after PK1 (it cites PK1's contract document), PK5 after PK1 (it pins PK1's behaviour), PK3 after PK1 and PK2 (behaviour).

## 6. The estimate

`fugaro plan graph` printed no estimate line for this plan on this machine (its output holds the graph, the levels and the critical path of 4 only), so none is quoted. It would be informational and reserve no budget.

## 7. Checks the plan takes

None reserved. A live check that `update` converges an installation holding real equal and differing entries is the owner's after the release (`fugaro update`, then `fugaro creds ls` in the owner's own terminal), and a new live check number is taken from the checklist's block only if the owner asks for one.

## 8. After-deploy steps

None beyond "run `fugaro update`". The release notes' `### For operators` says so, in the release's own file, if `docs/releases/` has one.

## Considered and declined

- A per-repository deny list on the project entry (D3675): a new field and a reader-version gate; the published admission is the existing tool.
- A contract task C1 for the name rule and accessor: tried, no gain on the graph (section 5).
- Reusing the single `provider-key--project` entry for every provider (U1): its capacity for several providers is unverified, and one entry per provider is the owner's ruling (D3671).
