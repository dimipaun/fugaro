# What the credentials service does when a run's credentials run out

Owner: Dimi Paun. Date: 2026-12-09.

## Need

When a run's tier A credentials (subscription OAuth tokens) are exhausted and the wait for the reset is longer than `wait_in_job`, the credentials service tells the run to pause, and that is the only behaviour it can choose. The owner must be able to control what happens at that point.

## Owner's words (2026-12-08/09)

"We need to be able to control the behaviour of credsrv when we need to pause. We should be able to choose between: pause, continue with one of the keys (hence using the extra credits) or use the anthropic api key."

"The idea is to be able to control what happens when we run out of tier A, and the wait is longer than wait_in_job. The options could be: halt, pause, continue with key, anthropic_api_key, named provider key. We might be able this way to remove pause.mode and fallback."

"What I meant by 'continue with key' is actually 'continue with this oauth token' (so we spend extra credits if the token is exhausted)."

## Options the owner named

- `halt`: end the run.
- `pause`: suspend the run and resume it at the reset (today's behaviour).
- continue with this OAuth token: keep serving on the token past its included usage, spending the account's extra credits.
- `anthropic_api_key`: serve on the project's Anthropic key.
- a named provider key.

## Wanted effect

One setting replaces `pause.mode` and `fallback`. Unset keeps today's behaviour (pause).

## Direction agreed in conversation (not yet decided)

- An ordered list of steps, per profile, in the project policy, default `[pause]`; a list always ends in `halt` or `pause`.
- Four kinds of step: `halt`, `pause`, `continue:<token>`, `key:<name>`.
- A step that spends money needs the budget block enforcing with a positive per-run cap, as `fallback: auto` does today.
- Open: whether Anthropic still answers 429 for an account with extra usage on; a live check settles it.
