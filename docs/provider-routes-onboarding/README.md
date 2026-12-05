# Provider routes onboarding

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered; D3738
(added by review) was confirmed on 2026-12-04.

**Owner:** Dimi Paun (the spec's header names none). Reconciled and planned 2026-12-04 against
`origin/main` at `2b8b73234`, amended after review round 1 the same day.

A user who wants a model served through OpenRouter, in a project set up with `fugaro setup`, should
not have to learn a config block or discover an ordering by failing. The spec came from one such
session. By the time it was reconciled, `models add` (#4658, in v0.33.0) already creates the
OpenRouter route, so the plan covers what is left: the first-key ordering, three refusals that name
a wrong or missing command, a stale help paragraph, and the setup guidance.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1–A4, findings F1–F17, decisions D3730–D3738 with the owner's answers (D3730–D3733 amended after review, D3738 added by review), open items O1–O5, UNVERIFIED U1. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Five text-only tasks (T1–T5) in two levels; T5 waits on T1 and T2 for two shared file sets. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:**
- **D3730:** drop spec item 5, as recommended; the four-module map reduced to three (D3736), then
  two text-only tasks added by review (D3738).
- **D3731–D3733 (amended after review: moot):** the `provider add` verb, a built-in preset, refused
  in an agent session. Answered as recommended before F1 was found; superseded by D3736.
- **D3734:** make the `accounts add` help agree with its closing line.
- **D3735:** name the credentials-service ordering in messages and docs only.
- **D3736:** drop `provider add` and keep three small modules.
- **D3737:** the `allow_data_to: *` default of `models add` is an open item, not a task.
- **D3738 (added by review, confirmed 2026-12-04):** add the hint on a failing `-key` name (T4), fix the
  stale `provider set` refusal and help (T5) and the wrong command in `providerKeyFacts` (T1), as
  text-only tasks; the `claude_models` sentence (F4) is declined.

**Numbers reserved:**
- Decisions **D3730–D3739**: D3730–D3738 used, D3739 unused.
- Checks: none. A first draft reserved 1000–1009; Check 1000 already exists.

**Also in this pull request:** a `docs/status.md` row for the spec, as CLAUDE.md requires; see [status](../status.md).

**What waits on something external:**
- the owner's go for each task;
- O1 (the route's default breadth), O2 (the rule document says `update` deploys the credentials
  service for every installation; the code needs an enrolled repository, which the owner questioned
  under always-shared) and O3 (an undiagnosed Cloud Build `credential` step failure) are the
  owner's and need no task here.
