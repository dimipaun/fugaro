# Spec: an engine has one home

Owner: Dimi Paun, 2026-12-25. From issue #6790; closes #6785 too.

## Problem

An engine is split over two files, and only one of them is published.

- `fugaro engines set --craft` writes the models to `<project>.repos.yaml` (`defaults.engines.NAME`). `fugaro engines use` writes the pick there (`defaults.engine`).
- `fugaro engines set --effort` writes the efforts to `<project>.yaml` (`engines.NAME.crafts.CRAFT.effort`, D4643).
- The policy publish reads `engines` and `engine` from `<project>.yaml` alone (`publishedEngines`, `internal/cli/project_cmd.go`). No code reads `defaults.engines` or `defaults.engine` into the node.

What follows, each seen on 0.48.0 or in a test on `main`:

1. A model or a pick set with the CLI never reaches the node, so no run gets it. After `engines set deep --craft coder=M --effort coder=high` and `project policy publish`, the node holds `deep` with the effort and no model, and `engines list --json` prints `"crafts": {}`.
2. `fugaro update` never converges (#6790). Under its effort hold an effort-only engine is published with no crafts, the read-back reports `engines differs`, and every rerun repeats it. This breaks the HARD RULE.
3. In a coding agent's session `engines set --craft ... --effort ...` writes the repos file, then refuses the effort write and exits 1 with "nothing was written" (#6785).

## Decisions (owner, 2026-12-25)

1. **An engine's one home is `<project>.yaml`**: `engines.NAME` (description, extends, strength, each craft's model and effort) and `engine` (default, repos, areas). It is where the publish, the effort and the grade migration already read and write. The repos file can be written by anyone who can write the runs bucket, so it must not be able to put a model into the node (D4130, D1628).
2. **In a coding agent's session, `engines set`, `rm` and `use` are refused up front**: nothing is written, one line names the command for the owner to run. This reverses D4138. Model choices are the owner's.

## Behaviour

### The writers

- `engines set`, `rm` and `use` edit `<project>.yaml` and no other file. One command is one write: models, efforts, description, extends and strength land together or not at all.
- Every check (flag shape, catalog rules, the agent-session refusal) runs before any byte is written.
- `engines rm NAME` removes the whole `engines.NAME`, efforts included. Its refusal while something points at the engine stays.
- A bare `--strength` on an engine only the node holds still copies it into the file whole (`enginesCopyFromNode`), now into `<project>.yaml`.
- The managed gate and `--ask` leave these three commands: the owner's write to their own file needs neither. The flag is removed.
- Each write still ends with the line that names `fugaro update`.

### The repos file

- `defaults.engines` and `defaults.engine` are retired from the repos file. A reader that meets them drops them with one note naming the local key, and never refuses the file (the D4634 shape, as for an effort there). An older teammate's file still parses.
- The settings registry, the writers' labels, `schemas/project-repos.schema.json` and the messages that name `defaults.engines.NAME...` (`claude_gate.go`, `recipes_skew.go`) follow.

### `fugaro update`

- Before the policy stage, `update` moves `defaults.engines` and `defaults.engine` from this machine's repos file into `<project>.yaml` and removes them from the repos file. It asks nothing.
- Merge rule: field by field, and what `<project>.yaml` already states wins. The repos file fills the rest. So the #6790 state (efforts in one file, models in the other) becomes one whole engine.
- One line per engine and per pick moved, by name. A value the local file overrode is named too.
- A pick that moves starts to apply: it never reached the node before. `update` says so in one line (`engine.default` and each repository or area entry it now publishes), because the next run of those repositories starts on that engine's models.
- If the move cannot be made (the file will not parse, the merged catalog breaks a rule), `update` says the real cause, leaves both files as they were and carries on with the other stages.
- A run in flight is untouched: it resolved its engine at bootstrap.

### The publish

- The read-back compares the node with what the publish meant to write, under the same effort hold. A held effort is not drift.
- An engine that states only efforts, with no model and no `extends`, publishes nothing while the hold stands, and is not drift. The effort stage publishes it later, as D4633 allows.
- A second `update` after a converged one writes nothing.

## Acceptance

1. `engines set deep --craft coder=M --effort coder=high`, then `project policy publish`: the node's `deep` holds the model and the effort; `engines list` shows the model. One file changed.
2. `engines use deep`, then publish: the node's `engine.default` is `deep`.
3. Convergence from 0.48.0: a local config with effort-only engines, a repos file with their models and a pick, no effort hold decided. One `fugaro update` ends with no drift, the node carries models, pick and (after the effort stage) efforts, the repos file holds neither key, and a second `update` is a no-op. `TestUpdateLeavesARunInFlightRunning` still passes.
4. In an agent session, `engines set` with `--craft` and `--effort`, `engines rm` and `engines use` each write nothing, exit non-zero and print one refusal line of at most 140 characters. A test pins both files unchanged.
5. A repos file that still carries `defaults.engines` parses, with one note.
6. `docs/multi-model.md`, `docs/repo-settings.md`, the commands' help, the website's CLI reference and any plugin skill that names these commands say `<project>.yaml`, in the same change. The release notes' `### For operators` is "run `fugaro update`".

## Out of scope

- Removing an engine from the node after `engines rm` (the publish keeps an engine only the node holds). Not checked here.
- Escalation, strength and the engine resolver.
- Any other key of the repos file.

## Open for the reconciliation

- The move reads this machine's repos file, which a `config publish` merge may have filled from the bucket. Whether the move should run once (a marker in the local config) or on every `update` that finds the keys. The spec's lean: every time, each moved value named, because the publish's own diff shows it and a marker is one more state to converge.
- Whether D4128's `--ask` removal needs a line in the no-prompt policy.
