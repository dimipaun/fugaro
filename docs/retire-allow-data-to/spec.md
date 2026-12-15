# Retire allow_data_to

Owner: Dimi Paun. Written 2026-12-14 from the owner's words while reconciling `enrolment-after-0-41-0` (PR #5557), where the owner moved this work into a spec of its own (D4199 there). The quotes are the owner's, unchanged; the answers are the owner's choices among the options put to them, as recorded in that reconciliation.

## The owner's words

> I don't think we need this at all. I think an account should, by default, serve all repos!

(said of `fugaro accounts allow`, the step #5528 found each new repository needed)

> Let's get rid of allow_data_to from providers too

## The owner's answers (2026-12-14)

- **Accounts (D4196 in #5557).** The per-account repository list is retired, not made optional: every Claude account serves every repository the project admits. `fugaro accounts allow` and `fugaro accounts deny` go, `fugaro accounts add` writes no list, and `fugaro update` removes the key from the local config.
- **No warning (D4197 in #5557).** An account serving every repository is the normal state; nothing flags it.
- **Providers (D4198 in #5557).** A model provider's `allow_data_to` is retired too: every provider serves every repository the project admits, and the "open provider" warnings go.
- **The default account.** The plain `claude-oauth-token` (its list lives in `project_secrets`) follows the same rule.
- **Key credentials.** Credentials declared with `accounts add --type anthropic|openrouter` serve every admitted repository, like providers.
- **Managed projects.** With no list to bound it, an agent session may no longer declare or store an account: only the owner's terminal does, and an agent's session is refused with the line to run.

## Context

#5528 (enrolment: neither `update`, `repos add` nor `status` names the account's `allow_data_to`) and the second-to-last comment of #5217 (a profile's account can't take a workspace pattern). PR #5557 removes the profile-side lists and the subset rule; this spec removes the credential-side lists.
