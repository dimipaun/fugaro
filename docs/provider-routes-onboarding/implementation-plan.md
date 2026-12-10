# Implementation plan: provider routes onboarding

**Status: plan only; nothing is implemented; no task approved.** Each task below needs the owner's
explicit go before any run starts.

This plan builds [spec.md](spec.md) as amended by [reconciliation.md](reconciliation.md), which wins
where they differ. The answers that shaped it: the `provider add` verb and its preset registry are
dropped because `models add` already creates the OpenRouter route (F1, D3736); the `allow_data_to: *`
default is an open item, not a task (D3737, O1); the first-key ordering is named in messages and
docs only (D3735); the `accounts add` help is made to agree with its closing line (D3734); review
review round 1 added T4 and T5 (D3738, confirmed by the owner 2026-12-04), and rounds 1 to 3 widened T1, T2 and T3.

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
- A message or paragraph about the credentials-service ordering says "no repository is enrolled",
  never "repository job" (always-shared removed per-repository jobs), and describes today's behaviour
  (O2): it goes if the owner changes the requirement.
  Since `docs/credentials-identity-repo` T8 and T9 the service starts with no repository and no job
  class, so the first key is set before any repository is enrolled, and a message does not say the
  service needs a repository job.
- Every command a message or guidance text names must exist on `main` and work as written; the task's
  test or its review checks each against `fugaro <command> --help`.

## Global constraints and review focus

| Input or failure mode | Pinned by |
| --- | --- |
| a refusal that tells the user a command to run names one that works (`models add` takes a model ID, not a provider) | T1, T4, T5 |
| guidance that mentions `models add` creating a route says it opens it to every repository, and how to narrow it | T3 |
| guidance that names a command the plugin lint allows in a `user-runs` block (`secrets set`, `creds set`, `setup`, `update`) puts it there, after the lead-in "the user runs it in their own terminal window, not through the agent"; `models add` and `models provider set` are not on the lint's list, so they stay in prose that says the owner runs them in their own terminal window, not through the agent, as `decisions.md` topic 3 already does, and T3's new test pins that sentence | T3 |
| no message or text echoes a value that looks like a key | T1, T4 |
| a message that states a cause states the real one, read from the config in `openBundleStore` (it has `lc`; `bundleStore` does not), and gives no setup advice for a workspace project | T1 |

## Slices and tasks

One slice, five small tasks. Each ships alone and is inert: messages, help and text only.

### T1: creds-messages
- Acceptance: (a) the missing-bundle refusal in `bundleStore.apiErr` is 140 characters or fewer, has
  no task id, keeps the pinned prefix "the credentials service's bundle container <id> is not in
  project", and ends with one next step chosen in `openBundleStore(ctx, lc)` (which has the config):
  "merge fugaro.yaml, run `fugaro setup`, then set the key" where an installation's config names no
  repository with a workflow; "run `fugaro update`" otherwise; no setup advice for a workspace
  project, whose bundle has no job table by design. `openBundleStore` is also called with the
  workspace owner's config (`doctor_workspace.go`), and `localcfg`'s `Workspace` key is the member's
  side, so the run first names the existing marker that tells the two configs apart; if there is
  none, it gives the setup advice only on the installation path or stops and reports. The "no
  repository job" case is a typed check, never `err != nil`, because `CredentialsJobAccounts` also
  errors for a repository that names no git provider; the length is as `TestMessagesAreLaconic`
  measures it (the format string with its placeholders); (b) the `providerKeyFacts` refusal says an undeclared provider is
  declared in the `providers` block, and that for the name `openrouter` alone `fugaro models add
  <model id>` creates the entry; (c) the allowlist drops each rewritten line that now ends at 140
  characters or fewer (the bundle line and the `providerKeyFacts` line, so two if both do) and
  `laconicAllowlistMax` drops by that number.
- Files: `internal/cli/creds.go`, `internal/cli/creds_test.go`,
  `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`. If no existing
  helper answers "the config names no repository with a workflow" without parsing an error string,
  the run adds one beside `infra.CredentialsJobAccounts` (`internal/infra/tfvars.go` and its test, two
  more files, predicted in the graph) or stops and reports; it never matches on message text.
- Interfaces: consumes `config.ProviderSecretConvention`; produces text only.
- Tests: `TestBundleMissingNamesItsNextStep` and `TestProviderKeyFactsNamesAWorkingCommand` (new,
  `creds_test.go`), `TestMessagesAreLaconic`, `TestLaconicAllowlistOnlyShrinks`, and the existing
  runbook test that pins the prefix.
- Command: `go test ./internal/cli -run 'TestBundleMissingNamesItsNextStep|TestProviderKeyFactsNamesAWorkingCommand|TestMessagesAreLaconic|TestLaconicAllowlistOnlyShrinks|CredentialsRunbook' -count=1`
- Red step: the two new tests assert the new sentences and fail on the current text; the laconic
  tests fail until the allowlist lines and the constant move together.
- Depends on: none.
- Commit: `creds: say the bundle refusal's next step and name a working command (T1, D3735, D3738)`
- Reviewer tier: opus with a mandatory independent review (the credentials service client).
- Owner-run: none.

### T2: key-credential-help
- Acceptance: with whitespace flattened (the help wraps the phrase across a line), `fugaro accounts
  add --help` no longer contains "not installed by this command yet", and for a provider key says
  that the credentials service serves it through `providers.<name>`, which must already be declared,
  and names `fugaro models add` as the way to route an OpenRouter model. The provider-key paragraph
  no longer says the key is stored under `credential-<name>-key`, because the closing line says no
  job mounts a copy; the name may stay in the text for the anthropic type if step 1, which reads
  `accountsAddKeyServingLine` and `providerKeyFacts`, shows it still holds there.
  `website/content/cli-reference.md` is regenerated.
- Files: `internal/cli/accounts_add.go`, `internal/cli/accounts_add_key_test.go`,
  `website/content/cli-reference.md` (regenerated with `go run ./ee/clidoc`; the run reads that
  command's own flags first).
- Interfaces: text only.
- Tests: `TestAccountsAddHelpAgreesWithTheKeyServingLine` (new; flattens whitespace before it
  compares), `TestCliReferenceIsCurrent`.
- Command: `go test ./internal/cli -run 'TestAccountsAddHelpAgreesWithTheKeyServingLine' -count=1 && go test ./ee/clidoc -run 'TestCliReferenceIsCurrent' -count=1`
- Red step: the new test asserts the three phrases above and fails on the current help.
- Depends on: none.
- Commit: `accounts add: make the key-credential help agree with its closing line (T2, D3734)`
- Reviewer tier: standard.
- Owner-run: none.

### T3: setup-guidance
- Acceptance: `plugin/skills/setup/reference/decisions.md` topic 3 (a) links `docs/multi-model.md`
  as an absolute URL on a host the lint allows (as the file's link to `docs/git-providers.md` does),
  (b) states that a provider coder needs `budget.mode: enforce` with a per-run cap before the user
  picks one, (c) states the order merge, `fugaro setup`, then the key, and (d) says `models add`
  opens a new route to every repository and how to narrow it (`models provider set
  --allow-data-to`). A lint-allowed command it names (`secrets set`, `setup`) sits in a `user-runs` block
  after the lead-in "the user runs it in their own terminal window, not through the agent"; `models
  add` and `models provider set` stay in prose that says the owner runs them in their own terminal
  window, not through the agent. `docs/multi-model.md`
  §3 and `docs/credentials-service/runbook.md` §3 carry the same ordering for a first-time project;
  the runbook keeps its pinned prefix and its "every installation" rule, and adds the caveat.
- Files: `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`,
  `docs/credentials-service/runbook.md`, `plugin/setup_skill_test.go`.
- Interfaces: text only; every command it names exists on `main`.
- Tests: `TestSetupSkillLinksMultiModelAndStatesEnforce` (new, in `plugin/setup_skill_test.go`), the
  plugin lint and own-terminal tests, and the existing docs tests that read `multi-model.md` and the
  runbook.
- Command: `go test ./plugin/ -run 'TestSetupSkillLinksMultiModelAndStatesEnforce|Lint|TestSkillsSayOwnTerminal' -count=1 && go test ./ee/plugincheck/... -count=1`, then `go test -count=1` over every package that `git grep -l 'multi-model.md' -- '*_test.go'` lists (`internal/cli`, `internal/config`, `internal/projectpolicy`, `internal/credsvc` and `internal/runner` among them) and over the runbook's docs tests
- Red step: the new test asserts the link, `enforce`, the ordering sentence and the "every
  repository" sentence in the skill and the own-terminal sentence beside `models add`, and fails on
  the current file.
- Depends on: none.
- Commit: `setup skill: link multi-model, state enforce, the ordering and the route breadth (T3, D3735)`
- Reviewer tier: opus with a mandatory independent review (an agent's prompt: plugin skills).
- Owner-run: none.

### T4: secrets-hint
- Acceptance: when `fugaro secrets set <name>` fails in `resolveSecretRepo` for a name ending `-key`
  that no provider entry owns, in a checkout with no `fugaro.yaml`, the returned error carries a hint
  of 140 characters or fewer: if it is a model provider's key, its name is `<entry>-api-key`, and
  `fugaro models add --help` says how a route is made. The hint is attached to the error returned by
  the call to `resolveSecretRepo` in `secretsSet` (`internal/cli/secrets.go`), so it never prints when
  the write succeeds and never touches `resolveSecretRepo` itself, which `doctor` and the secrets
  list share. It does not claim the name is a provider's, and it contains no value.
- Files: `internal/cli/secrets.go`, `internal/cli/secrets_test.go`.
- Interfaces: consumes `config.ProviderSecretConvention` and `config.ReservedProviderSecret`;
  produces text only.
- Tests: `TestSecretsSetKeyNameHintsTheConvention` (new: `openrouter-key` fails with the hint;
  `deploy-key` with a working repository does not print it), `TestMessagesAreLaconic`, and the
  existing `doctor` secret-scope tests.
- Command: `go test ./internal/cli -run 'TestSecretsSetKeyNameHintsTheConvention|TestMessagesAreLaconic|Doctor.*Secret' -count=1`
- Red step: the new test runs `secrets set openrouter-key` against a config with no provider and
  asserts the hint on the error; it fails on the current output.
- Depends on: none.
- Commit: `secrets set: hint the <entry>-api-key convention on a -key name failure (T4, D3738)`
- Reviewer tier: opus with a mandatory independent review (`secrets set`).
- Owner-run: none.

### T5: route-messages
- Acceptance: the `modelsProviderRefuseNew` refusal and the `models provider set --help` text say
  that `fugaro models add <catalog id>` creates the `openrouter` route, instead of saying only to
  write the entry in the file; each rewritten message is 140 characters or fewer, so its allowlist
  line goes and `laconicAllowlistMax` drops with it; `website/content/cli-reference.md`
  is regenerated.
- Files: `internal/cli/models_provider.go`, `internal/cli/models_provider_test.go`,
  `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go`,
  `website/content/cli-reference.md`.
- Interfaces: text only.
- Tests: `TestModelsProviderRefuseNewNamesModelsAdd` (new), `TestMessagesAreLaconic`,
  `TestLaconicAllowlistOnlyShrinks`, `TestCliReferenceIsCurrent`.
- Command: `go test ./internal/cli -run 'TestModelsProviderRefuseNewNamesModelsAdd|TestMessagesAreLaconic|TestLaconicAllowlistOnlyShrinks' -count=1 && go test ./ee/clidoc -run 'TestCliReferenceIsCurrent' -count=1`
- Red step: the new test asserts the new sentence and fails on the current text.
- Depends on: T1, because both rewrite `testdata/laconic_allowlist.txt` and `laconicAllowlistMax`; T2,
  because both regenerate `website/content/cli-reference.md`.
- Commit: `models provider set: say models add creates the openrouter route (T5, D3738)`
- Reviewer tier: standard.
- Owner-run: none.

## Parallel execution

T1, T2, T3 and T4 need nothing from each other and run at once. T5 waits for T1 and T2 and nothing
else.

- **Levels:** level 0 holds T1, T2, T3 and T4; level 1 holds T5.
- **Critical path:** T1 then T5 (or T2 then T5). The only sequential reasons are two shared file
  sets (below).
- **Edges kept:** T5 needs T1, reason "kept: both rewrite lines of `testdata/laconic_allowlist.txt` and
  `laconicAllowlistMax`; two writers of one file cannot share a level"; T5 needs T2, reason "kept:
  both regenerate `website/content/cli-reference.md`". No interface is involved, so a contract would
  break nothing.
- **Edges broken:** none. With the decoupling pass on (`fugaro settings planning.decoupling` reads
  `true`) there was no edge an interface could break.

### Shared files

| File | Writers | Level |
| --- | --- | --- |
| `internal/cli/creds.go`, `creds_test.go` | T1 | 0 |
| `internal/cli/testdata/laconic_allowlist.txt`, `internal/cli/laconic_census_test.go` | T1, then T5 | 0, then 1 |
| `internal/cli/accounts_add.go`, `accounts_add_key_test.go` | T2 | 0 |
| `website/content/cli-reference.md` | T2, then T5 | 0, then 1 |
| `plugin/skills/setup/reference/decisions.md`, `docs/multi-model.md`, `docs/credentials-service/runbook.md`, `plugin/setup_skill_test.go` | T3 | 0 |
| `internal/cli/secrets.go`, `secrets_test.go` | T4 | 0 |
| `internal/cli/models_provider.go`, `models_provider_test.go` | T5 | 1 |

No level holds two writers of one file. There are no contracts and no stubs, so no integration task.

## Dependencies broken and kept

Broken by contract: none. Kept: T5 needs T1 and T2 (above). Considered and declined: a `C-provider-add`
contract and an `I-provider-add` integration, which the first draft held (both vanished with the
`provider add` verb, D3736); and a fix to the `modelsUseClaimCheck` sentence "No command creates a
route" (F4), because only a `claude_models` pin that names an undefined route reaches it.

## Estimate

`fugaro plan graph` (0.33.1) printed **no estimate line** for this plan. What the read did print: 5
tasks, 2 levels, a critical path of length 2 and the two kept edges. The task tiers (`small`,
`trivial`, `small`, `trivial`, `small`) are the expectation a run is dispatched at; this is
informational, it reserves no budget, and it is not a figure the plan holds to.

## Checks the plan takes

None. No check number is reserved (the first draft's 1000–1009 collided with an existing Check 1000).

## After-deploy steps

None. All five tasks are text; no backfill, secret or configuration change follows.

## Owner-run

None. Whether a `fugaro run` serves an OpenRouter model for a project whose route came from
`models add` (U1) is the owner's first run, after these land.
