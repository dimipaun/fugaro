# Reconciliation: a workflow command is a list of lines

Checked against `main` at e8a06192d3 (2026-12-11). Where this file and `spec.md` disagree, this file wins.

One capability; no capability map.

## What changed from the spec

The list form arrives as **`fugaro.yaml` version 2** through the existing version chain (D3422, D3423), not by retyping version 1 (D3950, amended after review).
- A version-2 file writes the six commands as lists. A string there is refused.
- A version-1 file reads exactly as today.
- Once the installation runs this release, `doctor`, `update` and `validate` name each repository still on version 1 through the two-release deprecation window. A later release refuses version 1 by its own ruling.
- Nothing breaks in this release, and `update` stays the whole upgrade.

## Assumptions

- A1. "The six keys" are `commands.build`, `test`, `lint`, `fix`, `render` and `probe`, in a workflow of `fugaro.yaml` and in a project-layer profile (`config.Commands`, used by both `config.Workflow` and `config.Profile`).
- A2. "This release" is the minor release that ships T1 to T9.

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| Changing a key's type | The `fugaro.yaml` version chain: `config.SupportedVersions`, `upgraders`, `upgradeTo` (`internal/config/versions.go`, D3422) |
| Naming each repository to edit | CV2 (`internal/cli/doctor_config_version.go`, D3423): `doctor` and `update` print one line per repository whose file is on a version inside its deprecation window |
| "Strings refused at once" | The window: two minor releases of notices, then a refusal by that release's own ruling (D3423) |
| Lines run in sequence | `image.setup` is a list, but its schema rule is Dockerfile-specific: it refuses a line starting with `[` or `-` |

- **F1 (Wrong).** The spec says the project layer is published as strings that `config publish` could normalize. It isn't: the launcher embeds the layer's raw text in the task (`embedProjectLayer`, `run_layer.go`), and the job's runner parses it (`runner.ResolveConfig`). `executableKeyValues` (`config_publish.go`) does more than render the publish banner: it feeds the `--executable-changes` gate, and it quotes the joined string, so a one-item conversion doesn't change what the gate sees. The layer has its own `version` (`ProjectLayer.Version`, "must be 1") and no conversion chain.
- **F2 (Gap).** Who reads a repository's `fugaro.yaml`, and at which release:
  - **The runner** upgrades itself to the launcher's release before it parses anything (`exec.go:upgradeToStamp` → `selfupgrade.Ensure`).
  - **A launcher** from before this release refuses a version-2 file before any run, with the chain's line "newer than the 1 this release reads: run `brew upgrade`".
  - **Three readers run the installation's release instead:**
    - the credentials service (`credsvc/workflowsecrets.go`, `config.RepoOf`), which can be reached mid-run;
    - Cloud Build's render and the daily image check (`fugaro image render` from the installation's pinned base, `images/derived/cloudbuild.yaml`);
    - the orchestrator daemon (`project_job.go:repoConfigAtTheRef`), which runs whatever binary its unit names, held at or above the required-CLI stamp.

  A file may therefore move to version 2 only once `update` of this release has run on its installation and its launchers run this release.
- **F3 (Rule).** Retyping a field without a version bump breaks CLAUDE.md ("removing or retyping one bumps that format's version"). The version-2 route follows the rule (D3950).
- **F4 (Gap).** This repository's own `build` and `test` are blocks of about 100 lines, with `if … fi` and a shell function, and `build` starts with `set -e`. One-line items would force a rewrite, so an item may span lines (D3952), and the conversion is always `x` → `[x]`.
- **F5 (Gap).** Two join forms fail:
  - `{ a\n} && { b\n}` lets an unbalanced quote in one item swallow the next item into a string.
  - `eval 'a' && eval 'b'` ignores an item's own `set -e` everywhere but the last item, because POSIX suspends errexit on the left of `&&`. Tested with dash and bash: `eval 'set -e; false; echo a' && eval 'echo b'` prints both lines and exits 0.

  R1's form avoids both.
- **F6 (Exists).** Every reader after the loader runs `sh -c` on a string: `internal/verify/verify.go`, `gate.go`, `artifact.go`, `image/local.go`, `Profile.HasExecutable` and `executableKeyValues`. Joining at load leaves them unchanged. `config show --json` and the config hash show the joined text.
- **F7 (Gap).** The `./script` existence check (`config.Check`) reads the first word of `build` and `test`. Once items are joined, that first word is the join's own text, so the check needs the items, which T1 exports.
- **F8 (Gap).** Today `upgradeTo` returns early when the file is already at the target version. After the bump, a version-1 file would go through `yaml.Marshal`, which re-orders keys and shifts every problem's line number (`config_test.go` pins line numbers). With no upgrader to run, version 1 must reach the decode as its own bytes.
- **F9 (Gap).** `Commands` is shared by `Workflow` and `Profile`, and `config.Resolve` merges the layer's raw tree into the repository's before decoding. A decoder that refused strings would refuse every version-1 layer, even under a version-2 file. So the version rule is checked on each file's own tree, before the merge, never in the decoder.
- **F10 (Gap).** These write a command:
  - `fugaro settings set` and the console's settings editor, which round-trips `settings --json`'s value through it. `settings_write.go:settingsSetList` has set semantics.
  - `fugaro workflow add/set --set commands.*` (`workflow.go`, `yamledit.SetScalar`, which refuses an existing sequence).
  - `fugaro config example` (`internal/config/example.yaml`).
  - `fugaro config init` and `project enroll`'s starter file (`config_init.go:minimalFugaroYAML`, which writes `version: 1`).
  - The CLI reference, generated by `ee/clidoc` into `website/content/cli-reference.md`.
- **F11 (Gap).** These show the string form: `README.md`, `docs/project-layer.md` (with its merge table, which gains the layer's version 2), `docs/base-image.md`, the plugin skills (`setup/SKILL.md`, `setup/reference/services-and-images.md`, `discovery.md`, `validation.md`, `working/reference/launch.md`, `landing/SKILL.md`), `docs/layered-config`, `docs/secrets-brokering`, and the website's pages and tests. Test fixtures written at version 1 still read and stay as they are, the setup skill's expected files (`plugin/testdata/repos/*/expected/fugaro.yaml`) included, since the skill writes the version D3953 names.
- **F12 (Gap).** Setting `DeprecatedIn` turns on CV2's notice for every version-1 fixture in `internal/cli`'s doctor and update tests (`doctor_config_version_test.go`'s `*NamesDeprecatedVersion` cases among them). Tests that pin `CurrentVersion == 1` include `retired_refuse_test.go`'s `TestRetiredKeysAreRejectedWithTheFix` and `config_test.go`'s version case, and `layer_test.go` and `internal/cli/settings_layer_test.go` pin "must be 1".
- **F13 (Rule).** By the owner's agent routing, a change to a plugin skill is reviewed by the security reviewer.

## Resolutions

- **R1. The join.** A one-item list is its item verbatim, so a converted file runs exactly as before. A longer list puts each item on its own top-level line, `eval '<item>'` with the item quoted for the shell. Every item but the last is followed by `__fugaro_rc=$?; [ "$__fugaro_rc" -eq 0 ] || exit "$__fugaro_rc"`. This form:
  - stops at the first failing item;
  - keeps an item's own `set -e`;
  - carries `cd`, `export`, functions and `set` across items;
  - fails only its own item on an unbalanced quote.

  It behaves the same in dash, bash and `sh`.
- **R2. The item rule.** An item is non-empty shell text and may span lines. No `image.setup` line rule applies. `build` and `test` need at least one item. On `lint`, `fix`, `render` and `probe`, an empty list `[]` means unset, so a version-2 workflow can clear a command its profile sets, as version 1's `""` does (D3954). Unknown keys under `commands` stay refused: the decoder keeps the strict decode, as `Rigor` and `JobProfile` do.
- **R3. The version rule, per file.** It is checked on each file's own tree before the merge (F9):
  - A version-2 `fugaro.yaml` or layer refuses a string in the six keys.
  - A version-1 file refuses a list there, naming `version: 2`.
  - The decoder accepts both, and version 1 reaches it as its own bytes (F8).
- **R4. The project layer** reads version 1 (strings) and version 2 (lists). This release's `update` doesn't rewrite it: an older CLI on another admin's machine, or the installation's base image before `update`, would refuse a version-2 layer. The owner moves the layer by setting `version: 2` and publishing. The release that refuses version 1 has `update` rewrite the layer first, as `stripTheLayerFirst` does:
  - the published object;
  - `stripTheLocalLayerFile`;
  - `fanOutTheLayerCopies`;
  - the executable gate passed through with unchanged values;
  - a warning in an agent's session.
- **R5. `settings`** shows a version-2 commands value as a JSON array text, one-item lists included, and a version-1 value as the string it is today. `settings set` writes a JSON array of strings as that list, in order with repeats kept, and any other value as a one-item list. Text that doesn't parse as a JSON array of strings, such as `[ -f x ] && make`, is a plain value. The metadata types (`meta_workflows.go`, `meta_layer.go`) stay `TypeString`, as `image.setup`'s do.
- **R6. No launch gate on the runner's release:** the runner is the launcher's release (F2).
- **R7. The notice waits for the installation.** The signal is the required-CLI stamp (`internal/versionstamp`):
  - `update` raises it to its own release (`update_version_stamp.go`), and holds it down until the credentials service runs that release.
  - A CLI below the stamp is refused, and the daemon holds.
  - `doctor` reads its cache (`doctor_required.go`).

  CV2's notice for version 1, from `update`, `doctor` and `validate`, prints only when the stamp is at or above this release. `update` also refreshes the installation's base image, which covers F2's Cloud Build reader. A repository is never urged to version 2 while a reader in F2 would refuse it.
- **R8. `DeprecatedIn`** is the minor release that ships this plan. T7 writes it, and adds the check to `docs/release.md`'s checklist beside `policySince`'s.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3950 | How existing repositories and the project layer cross to lists | First asked as "two releases" against "refuse now"; after review, asked again as `fugaro.yaml` version 2 through the existing chain | First answer, 2026-12-11: refuse strings in one release (not the recommendation). **Amended after review:** the premise that only a retype could deliver one shape was wrong. The version chain (D3422) exists for this, and retyping version 1 breaks the field rule (F3). **Owner, 2026-12-11: version 2; version 1 read as today and named through the D3423 window.** |
| D3951 | Does `update` open the one-line conversion pull request in each repository? | No: CV2's notices name each repository | **No, name it.** Owner, 2026-12-11. |
| D3952 | May a list item span several lines? | Yes: an item is any non-empty shell text, so `x` → `[x]` always converts with the same meaning (F4) | **Yes.** Owner, 2026-12-11. |
| D3953 | What do `fugaro config init` and the enroll starter write before the installation is updated? A version-2 file there is refused mid-run by the old credentials service (F2) | Version 1 until the required-CLI stamp reaches this release, then version 2 | **As recommended.** Owner, 2026-12-11 (round-3 review). |
| D3954 | How does a version-2 workflow clear a command its profile sets? | `[]` means unset on `lint`, `fix`, `render` and `probe` | **As recommended.** Owner, 2026-12-11 (round-3 review). |

Earlier answers that shaped the spec (owner, 2026-12-11): the list form only (now: in version 2); lines joined at load; the six keys in `fugaro.yaml` and in the project layer, with `rerun_failed.command` kept a string.

## Open tensions

None.

## Open items

None.

## UNVERIFIED

- U1. How `fugaro settings` reads `image.setup` today, and whether R5's JSON-array text matches it. T5 settles it first, from `settings_read.go` and `settings_write.go`.
