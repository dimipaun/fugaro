# Three issues: per-craft output limit, runner git fence, follow-up on red CI

Owner: Dimi Paun. Written 2026-12-23 from the owner's words: "create spec for 5984, 6464, 5927, 6432", the issues below, as filed, unchanged. #5927 is a merged pull request, not an issue; the owner dropped it (its follow-ups, #5928, are in docs/issues-6115-6138-6154-5928).

## #5984: Per-craft output token limit

The output token limit is per role: `agent.max_output_tokens` has only `coder` and `reviewer` (`config.Agent.MaxOutputFor`). The first-line review and the merge judge get the coder's limit; the senior review, security review and triage share the reviewer's.

A craft whose model has a smaller maximum output than its role's limit is refused by the gateway, and nothing can set a limit for that craft alone. Example: a security review on a model capped below the senior reviewer's 32000.

Proposal: an optional per-craft output limit that falls back to the role's when unset. It touches the gateway, so it is a security path.

Found while reconciling docs/merge-judge-slot (owner chose a separate issue, 2026-12-19).

🤖 Generated with [Claude Code](https://claude.com/claude-code)



## #6464: security: the runner's git obeys git config the agent can write

The runner runs git outside the agent's fence on a checkout whose git config the agent can write (noted for publications in SECURITY.md). A fix was started in #6457 and failed two reviews; it moves past 0.47.0.

To finish it:
- finish and re-review the hardening, including the reviews' open findings;
- refuse a run whose config names a filter or merge driver the runner would drop, naming the key;
- the runner's network git must not take transport or TLS settings from the checkout;
- resolve the runner's own tools from paths the agent cannot write.

🤖 Generated with [Claude Code](https://claude.com/claude-code)


## #6432: Start a follow-up run when a PR's CI turns red

When a pull request's CI turns red, start a follow-up run fed with the failing checks.

The final verify stays light and CI is the merge gate (#5782). So a red CI result is the expected way a missed test shows up, and it should come back to Fugaro as an input rather than as work for a person.

- Already there: `gitprov.Checks` and `ChecksState` read a PR's CI result, and the orchestrator uses them (`internal/cli/orchestrator_triage.go`, `internal/orchestrator/escalate_merge.go`).
- Missing: the step from "CI failed on a ready PR" to a follow-up run, with the names of the failed checks (and their log tail where the host gives it) in the brief.


