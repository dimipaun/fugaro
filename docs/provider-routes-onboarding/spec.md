# Provider routes can only be created by hand-editing config; OpenRouter is not a well-known provider

## Problem
During /fugaro:setup (fugaro 0.32.2, project `sandbox`) the user wanted a DeepSeek coder through OpenRouter and hit these, in order:
1. `fugaro models provider set` refuses a name not already in the file: "the entry has to be in the file already... no flag here writes that list". No other command writes the first `providers:` entry. The only path is hand-editing ~/.config/fugaro/projects/<project>.yaml per docs/multi-model.md §2, which the setup skill does not link. The user's standing rule is no manual editing of config files.
2. `fugaro secrets set openrouter-key` failed with "cannot tell the git provider of <owner>/<repo>": a provider's secret name is treated as project-wide only once a `providers:` entry exists, otherwise it is read as a repository secret. The conventional name is `<entry>-api-key` (docs/multi-model.md §2), which nothing in the CLI says at the point of failure.
3. `fugaro accounts add --type openrouter` declares a credential and stores a key, but its own help says a run does not serve it yet, so it looks like the answer and is not.
4. `fugaro routing set <pattern> provider:openrouter` needs a provider the project already declares.
5. After the entry existed, `fugaro secrets set openrouter-api-key` failed: the credentials service's bundle container is created only by installation Terraform, `fugaro update` deploys the service only on an installation with the Firebase backend and at least one repository job, and a first-time project has no repository job until `fugaro setup` runs after the merge. The error says "apply the installation with the credentials service on" and does not name that ordering.
6. The built-in price catalog already lists OpenRouter models (e.g. deepseek/deepseek-v4-flash), so OpenRouter is known for prices but not as a provider.
7. A provider model needs the gateway in enforce mode with a per-run cap; `sandbox` was in observe. That requirement surfaced only from docs/multi-model.md, not from setup.

## Proposal (to be reconciled against the code)
- `fugaro models provider add <preset>` that creates a `providers:` entry from a built-in preset (`openrouter` first: kind anthropic-compat, base_url https://openrouter.ai/api, auth bearer, secret `openrouter-api-key`), taking --models and --allow-data-to. The widening leaves stay refused to an agent session (D2617): the command is the owner's, run in their terminal.
- `fugaro secrets set` for a provider's conventional name works, or fails with a message that names the missing providers entry or the missing credentials-service bundle and the exact next command, including the merge, `fugaro setup`, then key ordering.
- The setup skill (skills/setup/reference/decisions.md topic 3, and services reference) links docs/multi-model.md and states the enforce-mode and per-run-cap requirement for a provider coder before the user chooses one.
- `fugaro accounts add --type openrouter` help or behaviour: either serve the credential or stop presenting it as the way to add OpenRouter.
- `fugaro models ls` / `fugaro craft ls` say when a requested model has no route, instead of leaving the user to find the gap.

## Open decisions for the owner
- Whether presets are built in or a project-layer file; whether `provider add` may be run by an agent session when the owner passes an explicit flag, or never.
- Whether the credentials-service bundle should be created by `fugaro setup`/`update` on a first-time project with no repository job.
- Whether `accounts add --type openrouter` is meant to be the future path, making `providers:` redundant.

## Evidence
fugaro 0.32.2; `fugaro models provider set --help`, `fugaro accounts add --help`, `fugaro routing set --help`, docs/multi-model.md §2; failed log secrets-set-20261203155236-94887; doctor check `credentials-service-deployed` on project sandbox.
