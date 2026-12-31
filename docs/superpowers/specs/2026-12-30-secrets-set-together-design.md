# `secrets set`: replace several workflow secrets together (#7528)

**Why.** A login is often two secrets. Replacing them takes two commands, and a run that starts in between gets the new username with the old password: its build fails with no hint why.

**Goal.** `fugaro secrets set NAME NAME...` asks for every value first, then stores them back to back. The gap shrinks from the time it takes to type a second command to a second or two.

**Not a goal.** A guarantee that no run ever gets a mix (owner, 2026-12-30). A run fetches each secret in its own call, so that needs the service to hold a set back and to serve each run from one moment. Nor can Fugaro help a run that holds a login the registry has since cancelled.

## Approaches

- **A. Workflow secrets only (picked by the owner, 2026-12-30).** One kind, one store, so one check up front covers every name.
- **B. Any name `secrets set` takes.** Each kind has its own checks and storage: more code, more ways to stop halfway, and no known pair that needs it.
- **Dropped: one secret holding the whole login.** Every repository's build would have to split it.

## Behavior

1. **Names.** With two or more, each must be in the project's `workflow_secrets` with a non-empty `allow_data_to`, and appear once. From a checkout whose repository a name does not list, `--project-wide` is needed, as with one name. Otherwise nothing is asked for or stored. The refusal gives the position ("name 2"), never the word: it may be a pasted value.
2. **Flags.** `--project-wide`, `--json` and the project flags work. Every other flag of the command is refused with several names, one added later included.
3. **Before any value is asked for:** the same access check, address check and agent-session refusal as for one name.
4. **Values.** At a terminal, one hidden prompt per name, in order. Otherwise stdin holds one line per name, in order; a missing or extra line stores nothing. Every value is checked before the first is stored. Ctrl-C at any prompt stores nothing.
5. **Store.** In the order given, one step line per name, through the existing intake call.
6. **A store that fails** stops the rest. The error names what was stored, what was not and what may have been (the intake gave no answer), and says to run the command again. The cause is on the failed step's line. The old values cannot be put back: the intake never returns a value.
7. **`--json`** with several names prints one document, also when a store fails: `{"project": "...", "secrets": [{"secret": "...", "version": "..."}]}`, holding what was stored.
8. **One name** works exactly as today, output included.

## Where

`internal/cli/secrets.go` and its help. No change to the intake, the credentials service, the runner, Terraform or any record, so it works as soon as the CLI is upgraded.

## Tests

Two names stored in order; an unlisted second word refused with no prompt, no call and no echo; a repeated name; too few and too many lines; a bad second value stores nothing; the second store failing, with its message and `--json`; refused flags; one name unchanged.

## Left to the builder

Exact wording (errors under about 140 characters) and how the single-name code is shared.
