# Implementation plan: provider routes onboarding

**Status: plan only; nothing is implemented; no task approved.** Each task below needs the owner's
explicit go before any run starts.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins
where they differ. The answers that shaped it: the capability map is three modules (D3730, D3736);
the `provider add` verb and its preset registry are dropped because `models add` already creates the
OpenRouter route (F1, D3736); the `allow_data_to: *` default is an open item, not a task (D3737,
O1); the first-key ordering is named in messages and docs only (D3735); the `accounts add` help is
reworded (D3734).

## Conventions every task follows

- Rules files: `CLAUDE.md` and the repository's `docs/contracts/config-ownership.md`; pointers, not
  copies.
- **Always:** a failing test first; one commit per task; the task's pull request names its `T#` and
  `D#`; run only the task's targeted tests, then `go vet ./internal/cli/...`.
- **Ask first:** any change to a command's flags, to a typed (owner-terminal) write, or to a message
  another test or golden file pins.
- **Never:** a secret-shaped literal in a test or in guidance text; a live cloud action by an agent;
  a change to which commands an agent session may run (D2617); editing outside the task's Files.
- Messages are text only: no task changes what any command does, writes or refuses.

## Global constraints and review focus

| Input or failure mode | Pinned by |
| --- | --- |
| a refusal that tells the user a command to run must name a command that exists on `main` | T1, T2, T3 each check every command they name against `fugaro <cmd> --help` in the test or the review |
| guidance must not widen a route silently: any text that mentions `models add` creating a route says it opens it to every repository | T3 |
| no message echoes a value that looks like a key | T1 |

## Slices and tasks

One slice, three independent tasks. Each ships alone and is inert: messages and text only.

### T1: secret-ordering
- Acceptance: the refusal `bundleStore.apiErr` returns for a missing bundle container names the order
  "merge the repository's `fugaro.yaml`, run `fugaro setup`, then set the key", and a `secrets set`
  failure for a name that ends in `-key` and is no provider's names the convention `<entry>-api-key`
  and `fugaro models add <id>`. Neither message includes any value.
- Files: `internal/cli/creds.go`, `internal/cli/creds_test.go`, `internal/cli/secrets.go`,
  `internal/cli/secrets_test.go`. Step 1 finds the call site that produces the
  `cloudEnv.repoSlug` failure for such a name (U2); if it lies outside these files the task stops and
  reports it rather than widening.
- Interfaces: consumes `config.ProviderSecretConvention` and `config.ReservedProviderSecret`;
  produces text only.
- Tests: `TestBundleMissingNamesTheOrdering` (new, `creds_test.go`),
  `TestSecretsSetKeyNameHintsTheConvention` (new, `secrets_test.go`).
- Command: `go test ./internal/cli -run 'TestBundleMissingNamesTheOrdering|TestSecretsSetKeyNameHintsTheConvention' -count=1`
- Red step: both tests assert the new sentences and fail on the current text.
- Depends on: none.
- Commit: `secrets set: name the first-key ordering and the <entry>-api-key convention (T1, D3735)`
- Reviewer tier: opus with a mandatory independent review (credentials client and `secrets set`).
- Owner-run: none.

### T2: key-credential-help
- Acceptance: the `fugaro accounts add --help` paragraph about a key credential no longer says its
  serving "is not installed yet" if U1 shows it is served, and says so plainly if it is not; in both
  cases it agrees with `accountsAddKeyServingLine` and names `fugaro models add <id>` as the way to
  route an OpenRouter model.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_add_key_test.go`.
- Interfaces: text only. Step 1 reads the result of U1; with no result the paragraph says what the
  closing line says and nothing stronger.
- Tests: `TestAccountsAddHelpAgreesWithTheKeyServingLine` (new).
- Command: `go test ./internal/cli -run 'TestAccountsAddHelpAgreesWithTheKeyServingLine' -count=1`
- Red step: the test compares the help paragraph with the closing line's claim and fails on the
  current pair.
- Depends on: none.
- Commit: `accounts add: make the key-credential help agree with its closing line (T2, D3734)`
- Reviewer tier: standard.
- Owner-run: U1's `fugaro run` is the owner's, before this task reads it.

### T3: setup-guidance
- Acceptance: `plugin/skills/setup/reference/decisions.md` topic 3 links `docs/multi-model.md`,
  states that a provider coder needs `budget.mode: enforce` with a per-run cap before the user picks
  one, states the order merge, `fugaro setup`, then the key, and says `models add` opens a new route
  to every repository and how to narrow it. `docs/multi-model.md` §3 carries the same ordering.
- Files: `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`,
  `internal/cli/docs_providers_test.go`.
- Interfaces: text only; every command it names exists on `main`.
- Tests: `TestSetupSkillLinksMultiModelAndStatesEnforce` (new, in `docs_providers_test.go`).
- Command: `go test ./internal/cli -run 'TestSetupSkillLinksMultiModelAndStatesEnforce|TestDocsProviders' -count=1`
- Red step: the test asserts the link, the word `enforce` and the ordering sentence in the skill and
  fails on the current file.
- Depends on: none.
- Commit: `setup skill: link multi-model, state enforce and the first-key ordering (T3, D3735)`
- Reviewer tier: opus with a mandatory independent review (an agent's prompt: plugin skills).
- Owner-run: none.

## Parallel execution

No task needs another's interface or behaviour, so the plan has **no edges**. All three run at once.
With the decoupling pass on (`fugaro settings planning.decoupling` reads `true`), there was no edge to
break: that is a different fact from a plan in which edges could not be broken.

- **Levels:** one level (T1, T2, T3).
- **Critical path:** the longest single task; nothing is sequential.
- **The one soft link:** T2 and T3 both name `fugaro models add`, which exists on `main`, so neither
  waits on the other or on T1.

### Shared files

| File | Writers | Level |
| --- | --- | --- |
| `internal/cli/creds.go`, `creds_test.go`, `secrets.go`, `secrets_test.go` | T1 | 0 |
| `internal/cli/accounts_add.go`, `accounts_add_key_test.go` | T2 | 0 |
| `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`, `internal/cli/docs_providers_test.go` | T3 | 0 |

No level holds two writers of one file. There are no contracts and no stubs, so no integration task.

## Dependencies broken and kept

Broken by contract: none (no edges). Kept: none. Considered and declined: a `C-provider-add` contract
and an `I-provider-add` integration, which the first draft of this plan held; both vanished with the
`provider add` verb (D3736).

## Estimate

`fugaro plan graph` (0.33.1) printed **no estimate line** for this plan. What the read did print: 3
tasks, 1 level, a critical path of length 1, no edges and no decoupling record. The task tiers
(`small`, `trivial`, `small`) are the expectation a run is dispatched at; this is informational, it
reserves no budget, and it is not a figure the plan holds to.

## Checks the plan takes

None from the reserved block (1000–1009). U1 is a single owner-run `fugaro run`, below.

## After-deploy steps

None. All three tasks are text; no backfill, secret or configuration change follows.

## Owner-run

U1, before T2 writes its paragraph: on a project that has a key credential declared with
`fugaro accounts add <name> --type openrouter` and no `providers:` entry, run a tiny `fugaro run` that
names an OpenRouter model and read whether it is served. No agent performs this.
