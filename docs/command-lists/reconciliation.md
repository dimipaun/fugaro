# Reconciliation: a workflow command is a list of lines

Checked against `main` at e8a06192d3 (2026-12-11). Where this file and `spec.md` disagree, this file wins.

One capability; no capability map.

## Assumptions

- A1. "The six keys" are `commands.build`, `test`, `lint`, `fix`, `render` and `probe`, in a workflow of `fugaro.yaml` and in a project-layer profile (`config.Commands`, used by both `config.Workflow` and `config.Profile`).
- A2. "Refused" means a load problem: `fugaro validate`, the launch, `update`'s read of a repository and the runner's bootstrap all stop on it, and each prints the fix.
- A3. The release that ships the list form is the release that refuses the string (D3950).

## Findings

| Spec concept | What the repository already has |
| --- | --- |
| A list of single-line shell lines | `image.setup`: a list, with the schema's line pattern (no `<<`, no trailing `\`, no leading `-` or `[`) |
| `update` names each repository | `update_repos_read.go` reads every enrolled repository's `fugaro.yaml` through the credentials service and marks one that does not resolve as unread, with the first problem's text |
| `update` migrates the project layer | `update_layer_routing.go` reads the published layer, rewrites it and republishes it in place (`publishLayer`) |

- **F1 (Wrong).** The project layer is not published as strings that `config publish` could normalize. The launcher embeds the layer's raw text in the task (`embedProjectLayer`, `run_layer.go`: `task.ProjectLayer.YAML` is `l.Raw`), and the job's runner parses it (`runner.ResolveConfig`). `executableKeyValues` in `config_publish.go` only renders the publish banner. So a list in the layer reaches the runner as a list, and spec §4 ("the wire keeps a string") holds only for documents written after the loader joins the lines: the verify settings (`verify.Settings`, written and read by the same binary in the job).
- **F2 (Gap).** The runner is baked into the job image (`images/base/Dockerfile` builds fugaro at `FUGARO_VERSION`), so a run uses the runner of the release its image was built at. A list that reaches a runner from before this release fails at bootstrap (a sequence can't decode into a string). A string that reaches a runner from this release fails too. Both failures are loud. The rule "a writer never judges a reader's release" allows no launch gate for a loud failure, so none is added.
- **F3 (Rule).** Refusing strings in one release conflicts with the rule that `fugaro update` is the whole upgrade (CLAUDE.md). `update_repos_read.go` runs `config.Resolve` on each repository's file. One that fails to parse is unread, and every per-repository stage of `update` skips it until a person edits the file. Its runs fail at launch (when the launcher reads the checkout's file) or at bootstrap. The owner chose this anyway (D3950).
- **F4 (Exists).** The line rules exist as `image.setup`'s item pattern in `schemas/fugaro.schema.json`. The new keys reuse it, and the loader checks the same rule so a file that skips the schema is still refused.
- **F5 (Exists).** Every reader after the loader takes a string: `runner.go` (the verify settings), `gate.go` (`sh -c` on `fix`, `gateCommand`), `artifact.go` (`render`, `probe`), `image/local.go` (the local image test), `layer.go` (`Profile.HasExecutable`) and the publish banner (`executableKeyValues`). Joining at load leaves them all unchanged. The banner's `strconv.Quote` of the joined text still shows a line split or merged as a change.
- **F6 (Gap).** The `./script` existence check (`config.Check`, `validate.go`) reads the first word of `build` and `test` only. It moves to the first word of every line of those two keys. Widening it to the other four keys is out of scope.
- **F7 (Gap).** `fugaro settings` lists the twelve keys (`workflows.*.commands.*`, `layer.profiles.*.commands.*`) as `TypeString` (`internal/settings/meta_workflows.go`, `meta_layer.go`), and its `--json` value is a string. `image.setup` is a list typed the same way. The commands keys follow `image.setup` in `settings` read and set; how `image.setup` behaves there is U2.
- **F8 (Gap).** `config.Resolve` merges maps key by key (`mergeLevel`), and a list replaces the list beneath it whole. A workflow's `test` list replaces its profile's; nothing concatenates.
- **F9 (Gap).** About 40 files on `main` write a command as a string: test fixtures (`testdata/config`, `testdata/project-layer`, `testdata/fixture-repo`, `plugin/testdata`, Go test literals in `internal/cli`, `internal/config`, `internal/runner`, `internal/credsvc`, `internal/settings`, `internal/e2e`), docs (`README.md`, `plugin/skills/setup/reference/services-and-images.md`, `docs/layered-config`, `docs/secrets-brokering`, `docs/plans`) and the website. The console, mobile and `shared/` don't read the keys.
- **F10 (Gap).** This repository's own `fugaro.yaml` writes `commands` as strings. Its runs use the job image built at the installed release, so the file can change only after the release's `update` has rebuilt the images. Changing it earlier fails every Fugaro run on this repository.

## Resolutions

- **R1. The join.** Lines are joined as `{ line1\n} && { line2\n}`: one shell, so `cd` and `export` carry over, a failure stops the rest, and a trailing `#` comment or `&` stays inside its own braces. A one-item list joins to the line itself, so the run's log and the banner show a one-line command exactly as today.
- **R2. The line rule** is `image.setup`'s (F4), enforced by the schema and by the loader.
- **R3. The refusal text** is one line naming the path and the fix, for example `workflows.default.commands.build: write it as a list: build: [make]`. `update`'s unread line, `doctor`, `validate`, the launch and the runner's bootstrap all print that problem's text, so each names its real cause.
- **R4. The project layer** is migrated by `update` in place, the way `update_layer_routing.go` migrates routing: each string command becomes a one-item list, and the layer is republished. A run in flight keeps the layer embedded in its task.
- **R5. No launch gate on the runner's release** (F2): the old runner's refusal is loud.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D3950 | How existing repositories and the project layer cross to lists (F2, F3) | Two releases: both forms load in N with strings named, refused in N+1, and N+1's `update` rewrites the layer. Cost: one release carrying both forms | **One release: refuse strings now.** Owner, 2026-12-11. **Not the recommendation.** Every repository not yet edited is skipped by `update` and fails its runs until a person edits it. |
| D3951 | Does `update` open the one-line conversion pull request in each repository? | No: `update` and `doctor` name each repository and the line. Writing to repositories needs the person-write admission from git-credentials-through-service §3, which isn't built | **No, name it.** Owner, 2026-12-11. |

Earlier answers that shaped the spec (owner, 2026-12-11): the list form only; the lines joined at load; the six keys in `fugaro.yaml` and in the project layer, with `rerun_failed.command` kept a string.

## Open tensions

- **D3950 against the hard rule** that `fugaro update` is the whole upgrade (F3). The owner chose this knowingly. The release's `### For operators` says that `update` names each repository whose `fugaro.yaml` needs the one-line edit, and that its runs fail until the edit lands.

## Open items

None.

## UNVERIFIED

- **U1.** Whether `update` republishes the project layer before or after the job images it rebuilds are ready. If it republishes before, a run launched in between embeds a list layer and fails on the old runner. T4 settles this by reading `update`'s stage order, and orders the layer rewrite after the image rebuild or says why it can't.
- **U2.** How `fugaro settings` reads and sets `image.setup` (a list typed `TypeString`). T3 settles it by reading `settings_read.go` and `settings_set.go`.
