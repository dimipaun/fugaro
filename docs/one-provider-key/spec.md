# One provider key per provider

Owner: dimi. Date: 2026-12-02.

## Problem

The credentials service's bundle holds a provider key once per (repository, credential) pair, as `repo-credential--<repo-slug>--<credential>` entries. On the owner's installation four entries hold the OpenRouter key (`dimipaun/fugaro`, `dimipaun/fugarosandbox`, `dimipaun/fugarosandbox2`, `edgeappinc/fugarosandbox`), and `repo-credential--edgeappinc-fugarosandbox-…--anthropic-api-key--project` sits beside the installation's `anthropic-api-key`. The owner expects the same value in all of them.

## Wanted

1. One entry per provider credential for the whole project, named for the provider (`openrouter-api-key`; `anthropic-api-key` stays as it is). A repository does not own a copy of a key.
2. The routing facts the service attaches when it forwards a call (today carried per repository entry) move to where they are read once per provider or per repository without holding the key.
3. `fugaro update` converges an installation that has the per-repository entries: it checks each holds the same value as the one entry it collapses into (never printing a value), collapses equal ones, and where two values differ keeps both and says in one line which and why. It deletes nothing it has not proved redundant. Nothing for the operator to run.
4. `fugaro creds ls` shows the result. Writers (`creds set`, `accounts add --type openrouter`, `secrets set` of a model provider's secret) write the single entry.
5. Adding or removing a repository stays no change to the bundle (the concepts stay orthogonal: no credential in a job's name, no infrastructure that scales with the number of repositories).

## Not wanted

No new flag, prompt or operator step. No change to who may write the bundle (`fugaro creds set` stays refused in an agent session). No value in any log, audit line or error.
