# Implementation plan: provider routes onboarding

**Status: plan only; nothing is implemented; no task approved.** Each task below needs the owner's
explicit go before any run starts.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins
where they differ. The answers that shaped it: the `provider add` verb and its preset registry are
dropped because `models add` already creates the OpenRouter route (F1, D3736); the `allow_data_to: *`
default is an open item, not a task (D3737, O1); the first-key ordering is named in messages and
docs only (D3735); the `accounts add` help is made to agree with its closing line (D3734); review
round 1 added T5 and widened T1 (D3738, awaiting the owner's confirmation, O4).

## Conventions every task follows

- Rules files: `CLAUDE.md`, `.claude/rules/credentials-service.md` and
  `docs/contracts/config-ownership.md`; pointers, not copies.
- **Always:** a failing test first; one commit per task; the task's pull request names its `T#` and
  `D#`; run only the task's targeted tests, then `go vet ./internal/cli/...`. A message stays at 140
  characters or fewer (`maxMessageChars`) and carries no task id.
- **Ask first:** any change to a command's flags, to a typed (owner-terminal) write, or to a message
  another test or golden file pins.
- **Never:** a secret-shaped literal in a test or in guidance text; a live cloud action by an agent;
  a change to which commands an agent session may run (D2617); editing outside the task's Files.
- Messages and help are text only: no task changes what any command does, writes or refuses.
- Every command a message or guidance text names must exist on `main` and work as written; the task's
  test or its review checks each against `fugaro <command> --help`.

## Global constraints and review focus

| Input or failure mode | Pinned by |
| --- | --- |
| a refusal that tells the user a command to run names one that works (`models add` takes a model ID, not a provider) | T1, T4, T5 |
| guidance that mentions `models add` creating a route says it opens it to every repository, and how to narrow it | T3 |
| guidance that names an owner-terminal command carries the setup skill's own phrase, "in your own terminal window, not through the agent", so the prompt never reads as telling an agent to run it | T3 |
| no message or text echoes a value that looks like a key | T1, T4 |
| a message that states a cause states the real one, read from the facts, not an assumed one | T1 |

## Slices and tasks

One slice, five small tasks. Each ships alone and is inert: messages, help and text only.

### T1: creds-messages
- Acceptance: (a) the missing-bundle refusal in `bundleStore.apiErr` is 140 characters or fewer, has
  no task id, and states its real cause as `infra.CredentialsInstallationFacts(lc)` reads it: for a
  project with no repository job, "merge the repository's `fugaro.yaml`, run `fugaro setup`, then
  set the key"; for any other cause, that cause; (b) the `providerKeyFacts` refusal names a command
  that works for an undeclared provider (`fugaro models add <model id>` for a catalog model, or
  declare the provider in the `providers` block), not `fugaro models add <provider>`; (c) the
  allowlist loses the bundle line and `laconicAllowlistMax` drops by one.
- Files: `internal/cli/creds.go`, `internal/cli/creds_test.go`,
  `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`.
- Interfaces: consumes `infra.CredentialsInstallationFacts` and `config.ProviderSecretConvention`;
  produces text only.
- Tests: `TestBundleMissingNamesItsCause` and `TestProviderKeyFactsNamesAWorkingCommand` (new,
  `creds_test.go`), `TestMessagesAreLaconic`, `TestLaconicAllowlistOnlyShrinks`.
- Command: `go test ./internal/cli -run 'TestBundleMissingNamesItsCause|TestProviderKeyFactsNamesAWorkingCommand|TestMessagesAreLaconic|TestLaconicAllowlistOnlyShrinks' -count=1`
- Red step: the two new tests assert the new sentences and fail on the current text; the laconic
  tests fail until the allowlist line and the constant move together.
- Depends on: none.
- Commit: `creds: state the bundle refusal's real cause and name a working command (T1, D3735, D3738)`
- Reviewer tier: opus with a mandatory independent review (the credentials service client).
- Owner-run: none.

### T2: key-credential-help
- Acceptance: `fugaro accounts add --help` no longer contains "not installed by this command yet" or
  the claim that a provider key is stored under `credential-<name>-key`, and does contain "credentials
  service" and `fugaro models add`; `website/content/cli-reference.md` is regenerated. Step 1 reads
  `accountsAddKeyServingLine` and `providerKeyFacts` so the new paragraph says what they say.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_add_key_test.go`,
  `website/content/cli-reference.md` (regenerated with `go run ./ee/clidoc`; the run reads the
  command's own flags first).
- Interfaces: text only.
- Tests: `TestAccountsAddHelpAgreesWithTheKeyServingLine` (new), `TestCliReferenceIsCurrent`.
- Command: `go test ./internal/cli -run 'TestAccountsAddHelpAgreesWithTheKeyServingLine' -count=1 && go test ./ee/clidoc -run 'TestCliReferenceIsCurrent' -count=1`
- Red step: the new test asserts the three phrases above and fails on the current help.
- Depends on: none.
- Commit: `accounts add: make the key-credential help agree with its closing line (T2, D3734)`
- Reviewer tier: standard.
- Owner-run: none.

### T3: setup-guidance
- Acceptance: `plugin/skills/setup/reference/decisions.md` topic 3 (a) links `docs/multi-model.md`,
  (b) states that a provider coder needs `budget.mode: enforce` with a per-run cap before the user
  picks one, (c) states the order merge, `fugaro setup`, then the key, and (d) says `models add`
  opens a new route to every repository and how to narrow it (`models provider set --allow-data-to`).
  Each owner-terminal command it names carries "in your own terminal window, not through the agent".
  `docs/multi-model.md` §3 carries the same ordering.
- Files: `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`,
  `internal/cli/docs_providers_test.go`.
- Interfaces: text only; every command it names exists on `main`.
- Tests: `TestSetupSkillLinksMultiModelAndStatesEnforce` (new, in `docs_providers_test.go`), the
  existing docs tests that read `multi-model.md`, and the plugin check.
- Command: `go test ./internal/cli -run 'Docs|TestSetupSkillLinksMultiModelAndStatesEnforce|TestMultiModelNamesDirectProviders' -count=1 && go test ./ee/plugincheck/... -count=1`
- Red step: the new test asserts the link, `enforce`, the ordering sentence, the "every repository"
  sentence and the own-terminal phrase beside each owner command, and fails on the current files.
- Depends on: none.
- Commit: `setup skill: link multi-model, state enforce, the ordering and the route breadth (T3, D3735)`
- Reviewer tier: opus with a mandatory independent review (an agent's prompt: plugin skills).
- Owner-run: none.

### T4: secrets-hint
- Acceptance: `fugaro secrets set <name>` for a name ending `-key` that no provider entry owns, in a
  checkout with no `fugaro.yaml`, prints a hint of 140 characters or fewer, ahead of the
  `repoSlug` failure, that names `<entry>-api-key` and `fugaro models add <model id>`. The hint
  contains no value. The path is `resolveSecretRepo` in `internal/cli/secrets.go`.
- Files: `internal/cli/secrets.go`, `internal/cli/secrets_test.go`.
- Interfaces: consumes `config.ProviderSecretConvention` and `config.ReservedProviderSecret`;
  produces text only.
- Tests: `TestSecretsSetKeyNameHintsTheConvention` (new).
- Command: `go test ./internal/cli -run 'TestSecretsSetKeyNameHintsTheConvention|TestMessagesAreLaconic' -count=1`
- Red step: the test runs `secrets set openrouter-key` against a config with no provider and asserts
  the hint; it fails on the current output.
- Depends on: none.
- Commit: `secrets set: hint the <entry>-api-key convention for a -key name (T4, D3735)`
- Reviewer tier: opus with a mandatory independent review (`secrets set`).
- Owner-run: none.

### T5: route-messages
- Acceptance: the `modelsProviderRefuseNew` refusal says that `fugaro models add <catalog id>`
  creates the `openrouter` route; the `modelsUseClaimCheck` sentence no longer says no command creates
  a route for `openrouter` (it stays true for a Claude ID, D785); both are 140 characters or fewer or
  stay allowlisted with their new text, and the allowlist and its constant move together.
- Files: `internal/cli/models_provider.go`, `internal/cli/models_provider_test.go`,
  `internal/cli/models_use.go`, `internal/cli/models_use_test.go`,
  `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go` (six: one
  past the five-file guide because the allowlist is two files; the run splits if it finds more
  messages).
- Interfaces: text only.
- Tests: `TestModelsProviderRefuseNewNamesModelsAdd` and `TestModelsUseClaimCheckOpenRouterRoute`
  (new), `TestMessagesAreLaconic`, `TestLaconicAllowlistOnlyShrinks`.
- Command: `go test ./internal/cli -run 'TestModelsProviderRefuseNewNamesModelsAdd|TestModelsUseClaimCheckOpenRouterRoute|TestMessagesAreLaconic|TestLaconicAllowlistOnlyShrinks' -count=1`
- Red step: the two new tests assert the new sentences and fail on the current text.
- Depends on: T1, because both rewrite `testdata/laconic_allowlist.txt` and `laconicAllowlistMax`.
- Commit: `models: say models add creates the openrouter route in two stale refusals (T5, D3738)`
- Reviewer tier: standard.
- Owner-run: none.

## Parallel execution

T1, T2, T3 and T4 need nothing from each other and run at once. T5 waits for T1 and nothing else.

- **Levels:** level 0 holds T1, T2, T3 and T4; level 1 holds T5.
- **Critical path:** T1 then T5. The only sequential reason is one shared file pair (below).
- **Edges kept:** T5 needs T1, reason "kept: both rewrite lines of `testdata/laconic_allowlist.txt` and
  `laconicAllowlistMax`; two writers of one file cannot share a level". No interface is involved, so
  a contract would break nothing.
- **Edges broken:** none. With the decoupling pass on (`fugaro settings planning.decoupling` reads
  `true`) there was no edge an interface could break.

### Shared files

| File | Writers | Level |
| --- | --- | --- |
| `internal/cli/creds.go`, `creds_test.go` | T1 | 0 |
| `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go` | T1, then T5 | 0, then 1 |
| `internal/cli/accounts_add.go`, `accounts_add_key_test.go`, `website/content/cli-reference.md` | T2 | 0 |
| `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`, `internal/cli/docs_providers_test.go` | T3 | 0 |
| `internal/cli/secrets.go`, `secrets_test.go` | T4 | 0 |
| `internal/cli/models_provider.go`, `models_provider_test.go`, `models_use.go`, `models_use_test.go` | T5 | 1 |

No level holds two writers of one file. There are no contracts and no stubs, so no integration task.

## Dependencies broken and kept

Broken by contract: none. Kept: T5 needs T1 (above). Considered and declined: a `C-provider-add`
contract and an `I-provider-add` integration, which the first draft held; both vanished with the
`provider add` verb (D3736).

## Estimate

`fugaro plan graph` (0.33.1) printed **no estimate line** for this plan. What the read did print: 5
tasks, 2 levels, a critical path of length 2 and the one kept edge. The task tiers (`small`,
`trivial`, `small`, `trivial`, `small`) are the expectation a run is dispatched at; this is
informational, it reserves no budget, and it is not a figure the plan holds to.

## Checks the plan takes

None. No check number is reserved (the first draft's 1000–1009 collided with an existing Check 1000).

## After-deploy steps

None. All five tasks are text; no backfill, secret or configuration change follows.

## Owner-run

None. Whether a `fugaro run` serves an OpenRouter model for a project whose route came from
`models add` (U1) is the owner's first run, after these land.
