# `secrets set` for several workflow secrets: plan

**Goal:** `fugaro secrets set NAME NAME...` reads every value, then stores them back to back.
**Spec:** [the design](../specs/2026-12-30-secrets-set-together-design.md). Owner approved it and the build, 2026-12-30.
**Method:** one task, built in session, then one security review of the branch.

**Constraints:** no prompt beyond the values; errors under about 140 characters; a word that is not a listed name is never printed; one name is unchanged.

**Review focus:** a pasted value as the second word; a value file with CRLF or no final newline; the store failing after the first value; an agent's session; a stdin with fewer lines than names.

## Task: several names

**Files:** `internal/cli/secrets.go`; new `internal/cli/secrets_together.go` and `secrets_together_test.go`.

- [x] Tests first, and see them fail: two names stored in order; refused second word (unlisted, listed for nobody, repeated) with no call and no echo; line counts and a bad second value store nothing; second store failing, message and `--json`; refused flags; agent session; two hidden prompts at a pty.
- [x] `secretsSetTogether(cmd *cobra.Command, o secretsOptions, names []string) error`: flags, names, access gate, `secretsIntakeRefusal`, address, values, stores.
- [x] `readValuesTogether(run *stepRun, cmd *cobra.Command, names []string) ([][]byte, error)`: `readStoreValue` per name at a terminal, else one line per name.
- [x] Split `storeWorkflowSecret` and its note out of `secretsSetWorkflowSecret`, so both paths make one call shape.
- [x] Help text. Targeted tests, the `Docs` tests, the config-read and message lists. Commit.
