# Reconciliation: a workflow command is a list of lines

Checked against `main` at e8a06192d3 (2026-12-11). Where this file and `spec.md` disagree, this file wins.

One capability; no capability map.

## What changed from the spec

The list form arrives as **`fugaro.yaml` version 2** through the existing version chain (D3422, D3423), not by retyping version 1 (D3950, amended after review).
- A version-2 file writes the six commands as lists. A string there is refused.
- A version-1 file still reads: the loader converts each string to a one-item list in memory.
- `doctor` and `update` name each repository still on version 1 through the two-release deprecation window. A later release refuses version 1 by its own ruling.
- Nothing breaks in this release, and `update` stays the whole upgrade.

## Assumptions

- A1. "The six keys" are `commands.build`, `test`, `lint`, `fix`, `render` and `probe`, in a workflow of `fugaro.yaml` and in a project-layer profile (`config.Commands`, used by both `config.Workflow` and `config.Profile`).
- A2. "This release" is the release that ships T1 and T2. It opens version 1's deprecation window.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| Changing a key's type | The `fugaro.yaml` version chain: `config.SupportedVersions`, `upgraders`, `upgradeVersion` (`internal/config/versions.go`, D3422) |
| Naming each repository to edit | `doctor_config_version.go` (CV2, D3423): `doctor` and `update` print one line per repository whose file is on a version inside its deprecation window |
| "Strings refused at once" | The window: two minor releases of notices, then a refusal by that release's own ruling (D3423) |
| Lines run in sequence | `image.setup` is a list, but its schema rule is Dockerfile-specific: it refuses a line starting with `[` or `-` |

- **F1 (Wrong).** The spec says the project layer is published as strings that `config publish` could normalize. It isn't: the launcher embeds the layer's raw text in the task (`embedProjectLayer`, `run_layer.go`), and the job's runner parses it (`runner.ResolveConfig`). `executableKeyValues` (`config_publish.go`) does more than render the publish banner: it feeds the `--executable-changes` gate. The layer has its own `version` (`ProjectLayer.Version`, "must be 1") and no conversion chain.
- **F2 (Exists).** The runner upgrades itself to the launcher's release before it parses anything (`exec.go:upgradeToStamp` → `selfupgrade.Ensure`), and an image below `selfupgrade.MinRunner` is refused at launch. So the file's reader in the job is always the launcher's release. A version-2 file meeting a launcher from before this release is refused at launch, with the chain's own line: "newer than the 1 this release reads: run `brew upgrade`".
- **F3 (Rule).** Retyping a field without a version bump breaks CLAUDE.md ("removing or retyping one bumps that format's version"). The version-2 route follows the rule (D3950).
- **F4 (Gap).** This repository's own `build` and `test` are blocks of about 100 lines, with `if … fi` and a shell function. One-line items would force a rewrite, so an item may span lines (D3952), and the conversion is always `x` → `[x]`.
- **F5 (Gap).** Joining items as `{ a\n} && { b\n}` lets an unbalanced quote in one item swallow the next item into a string and run what follows. R1 quotes each item instead.
- **F6 (Exists).** Every reader after the loader takes a string: `runner.go` (the verify settings), `gate.go`, `artifact.go`, `image/local.go`, `Profile.HasExecutable` and `executableKeyValues`. Joining at load leaves them unchanged.
- **F7 (Gap).** The `./script` existence check (`config.Check`) reads the first word of `build` and `test`. Once items are joined, that first word is the join's own text, so the check needs the items themselves (T1).
- **F8 (Gap).** These write a command and must write a list in a version-2 file:
  - `fugaro settings set` on the twelve keys (`meta_workflows.go`, `meta_layer.go`, both `TypeString`).
  - The console's settings editor, which round-trips `settings --json`'s value through `settings set`.
  - `fugaro workflow add/set --set commands.*` (`workflow.go`, `yamledit.SetScalar`).
  - `fugaro config example` (`internal/config/example.yaml`).
  - The CLI reference's help examples.
- **F9 (Gap).** These show the string form: `README.md`, the plugin skills (`setup/SKILL.md`, `setup/reference/services-and-images.md`, `discovery.md`, `validation.md`, `working/reference/launch.md`, `landing/SKILL.md`), `docs/layered-config`, `docs/secrets-brokering`, `website/content/cli-reference.md` and the website's pages and tests. Test fixtures written at version 1 still read and stay as they are.
- **F10 (Gap).** This repository's `fugaro.yaml` can move to version 2 only once every launcher of this repository runs this release (F2). `scripts/verify_select_test.go` parses it, and reads either version.
- **F11 (Rule).** By the owner's agent routing, a change to a plugin skill is reviewed by the security reviewer.

## Resolutions

- **R1. The join.** A one-item list is its item verbatim, so a converted file runs exactly as before. A longer list joins as `eval '<a>' && eval '<b>'`, each item quoted for the shell:
  - Each item is parsed on its own: an unbalanced quote fails that item and stops the list.
  - `eval` runs in the same shell, so `cd`, `export`, functions and `set` carry across items.
- **R2. The item rule.** An item is non-empty shell text and may span lines. No `image.setup` line rule applies.
- **R3. Version 1 in this release.** It reads as today, and a list there is refused with one line naming `version: 2`. `SupportedVersions` records version 1 with `DeprecatedIn` set to this release, which turns on CV2's notices in `doctor` and `update`.
- **R4. The project layer** reads version 1 (strings, converted in memory) and version 2 (lists). This release's `update` doesn't rewrite the layer: an older CLI on another admin's machine would refuse a version-2 layer at launch. The owner moves the layer by setting `version: 2` and publishing. The release that refuses version 1 has `update` rewrite the layer first, as `stripTheLayerFirst` does: the published object, `stripTheLocalLayerFile`, `fanOutTheLayerCopies`, the executable gate passed through with unchanged values, and a warning in an agent's session.
- **R5. `settings`** reads a one-item list as its item, and a longer list as a JSON array text. `settings set` writes a plain value as a one-item list and a JSON array as that list, so the console's round trip keeps the items. A one-item value's meaning is unchanged.
- **R6. No launch gate on the runner's release:** the runner is the launcher's release (F2).

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3950 | How existing repositories and the project layer cross to lists | First asked as "two releases" against "refuse now"; after review, asked again as `fugaro.yaml` version 2 through the existing chain | First answer, 2026-12-11: refuse strings in one release (not the recommendation). **Amended after review:** the premise that only a retype could deliver one shape was wrong. The version chain (D3422) exists for this, and retyping version 1 breaks the field rule (F3). **Owner, 2026-12-11: version 2; version 1 converted in memory and named through the D3423 window.** |
| D3951 | Does `update` open the one-line conversion pull request in each repository? | No: CV2's notices name each repository | **No, name it.** Owner, 2026-12-11. |
| D3952 | May a list item span several lines? | Yes: an item is any non-empty shell text, so `x` → `[x]` always converts with the same meaning (F4) | **Yes.** Owner, 2026-12-11. |

Earlier answers that shaped the spec (owner, 2026-12-11): the list form only (now: in version 2); lines joined at load; the six keys in `fugaro.yaml` and in the project layer, with `rerun_failed.command` kept a string.

## Open tensions

None.

## Open items

- O1. Confirm D3950's amended text, recorded above as the owner's answer of 2026-12-11.

## UNVERIFIED

- U1. How `fugaro settings` reads and sets `image.setup` today, and whether R5's JSON-array form matches it. T4 settles it first, from `settings_read.go` and `settings_set.go`.
