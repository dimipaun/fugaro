# Implementation plan: your own pool at the grant

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented; G1 approved by the owner on 2026-12-21, not launched.** For 0.46.0 (D4780), landed before personal-pools-default S2 (D4781).

## Conventions

- `CLAUDE.md`, `.claude/rules/credentials-service.md`, `.claude/rules/tests.md`.
- Hermetic tests only (`httptest`, `internal/gcpfake`, `t.TempDir()`); no secret-shaped literal.
- **Always:** the named tests, then `go build ./... && gofmt -l . && go vet ./...`, and `go test ./internal/cli/ -run Docs` for the checklist row. **Ask first:** any change to the slip's stored shape. **Never:** a `.github/workflows` edit, a live cloud action by an agent, a prompt or confirmation step, `--total-timeout`.
- Messages a person reads stay under about 140 characters.
- The decoupling pass is on (`planning.decoupling: true`). The plan has one task, so there is no edge to break.

## Global constraints and review focus

- A run is served only from a pool its verified launcher owns or is allowed on. The personal read keys on the grant's verified principal, never on a name the call sent.
- A name the published node holds in either block never reaches the store (`poolHeldByNode`).
- A `pool` source never resolves to a personal pool.
- A store that cannot be read is unavailable, never a refusal and never an admission.

## Slice G: `grant`

#### G1: the grant admits your own named pool
- Acceptance: `POST /v1/slip` with `named_pool` naming the caller's own personal pool in this project, on a migrated node, is granted and the slip records `named_pool` (R1, R2, R5, R7). The same name from another person is refused with `errGrantNoPool`; a name in `craft_pools` that does not serve the caller is `errGrantNotInPool`, and a name only in `model_routing.pools` is `errGrantNoPool`, even when the caller has a personal pool of that name (R1, F4); a service-account caller naming an unpublished pool is `errGrantNoPool`; a declared personal pool with no members is granted (R5); a `named_pool` that fails `config.ValidCredentialRef` is `errGrantNoPool` and never read from the store (R1b); a personal name as a `pool` source is `errGrantNoPool` (F3); an unmigrated node is `errGrantNoPool` (R4); an unreadable store answers unavailable with `personalPoolStoreUnread`, and the store's error is logged only (R3). `migrated` and `poolHeldByNode` judge `grantPool`'s own policy read (R1a). The comments on `errGrantNoPool` and `grantPool` state the new rule. `errGrantNoPool` reads `no published pool or pool of yours has that name` (R6). `docs/gcp-live-checklist.md` gains Check 1530, NOT RUN: on an installation where the owner ran `fugaro accounts add` (so pool `mine` exists) and a Claude chain starts with `launcher-pool`, the owner launches `fugaro run --pool mine "<a task>"` and reads `gcloud storage cat gs://<bucket>/runs/<slug>/<run>/result.json` for stages whose `source` is of kind `launcher-pool` on pool `mine`, and sees no `this run's slip was not granted` warning at launch (D4782; Check 883 reads the same file).
- Files: `internal/credsvc/slip.go`, `internal/credsvc/slip_chain_test.go`, `docs/gcp-live-checklist.md`.
- Tests (new, in `slip_chain_test.go`, on a migrated policy with a `model_routing` block and a personal pool written to the store; `slipChainSvc`'s `poolPolicyDoc` is unmigrated): `TestYourOwnNamedPoolIsGranted`, `TestYourEmptyNamedPoolIsGranted`, `TestAnotherPersonsNamedPoolIsRefused`, `TestYourOwnPoolNeverShadowsAPublishedName` (both blocks), `TestAServiceAccountGetsNoPersonalNamedPool`, `TestAPersonalPoolIsNotAPoolSource`, `TestAnUnmigratedNodeGrantsNoPersonalPool`, `TestAnUnreadablePersonalStoreIsUnavailable`, `TestAMalformedNamedPoolIsNotReadFromTheStore`. Existing: `TestANamedPoolIsGrantedOnlyToItsOwner`, `TestTheGrantCoversOnlyTheTablesSources`, `TestLauncherPoolIsTheSlipOwners`.
- Command: `go test ./internal/credsvc/ -run 'TestYourOwn|TestYourEmpty|TestAnotherPersonsNamedPool|TestAServiceAccountGetsNo|TestAPersonalPoolIsNot|TestAnUnmigratedNode|TestAnUnreadablePersonalStore|TestAMalformedNamedPool|TestANamedPool|TestTheGrant|TestLauncherPool|TestSlip' -count=1 && go test ./internal/cli/ -run Docs -count=1`
- Red step: `TestYourOwnNamedPoolIsGranted` fails today (`errGrantNoPool`).
- Depends on: nothing.
- Commit: `credsvc: the grant admits a pool of your own named with --pool (#6161)`
- Reviewer tier: opus, independent security review; land only on the owner's word.

## Levels and critical path

| Level | Tasks |
| --- | --- |
| 1 | G1 |

Critical path: G1. One task, one run.

## Outside this plan

- personal-pools-default **S2** writes `slip.go` too, and starts after G1 lands (D4781): its plan's S2 now names G1 in its dependencies (this PR). The edge is text only, since a graph cannot hold another plan's node.

## Shared files

| File | Writers |
| --- | --- |
| `internal/credsvc/slip.go` | G1; later personal-pools-default S2 |
| `docs/gcp-live-checklist.md` | G1; personal-pools-default D2 (Check 1520, separate row) |

## Contract-first pass

On, and nothing to break: the plan has one task. The only dependency is S2 on G1 across plans, and S2 needs G1's behaviour in the same function, not an interface, so it is kept.

## Owner-run

- **Check 1530**, after the 0.46.0 release, on Check 1520's setup (`fugaro accounts add`, a `launcher-pool` chain): one run on `--pool mine`. Numbers 1530–1539 are reserved; only 1530 is used.

## Cost

One run of one task at the repository's own caps; the review is one opus review.
