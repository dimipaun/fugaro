# Engines: a default engine, a removal that sticks, and the engines-one-home follow-ups

- Owner: Dimi Paun. Written 2026-12-25, from a brainstorm in the owner's session and issues #6833 to #6837.
- Base: `integration/0.50.0`, where engines-one-home (docs/engines-one-home) landed.

## Why

The owner wants to say which engine a project runs by default, to take that word back, and to have a sensible answer when no default is named. Engines-one-home left six product decisions (#6833) and four lists of follow-ups (#6834 to #6837). This spec settles the six and schedules the rest.

## 1. The default engine

1. An engine can be designated the project's default. At most one engine is the default at any time.
2. Designating none removes the default.
3. With no default designated, a run uses the weakest engine.
4. `fugaro engines use NAME` stays the way to set the default: it writes the one `engine.default` scalar. No per-engine `default: true` flag.
5. `fugaro engines use --none` clears the default. With `--repo`, or `--area --name`, it clears that pick instead.
6. The weakest engine is the one with the lowest `strength`. Only engines that carry a strength count. If no engine carries one, the run gets no engine, as today.
7. The weakest fallback is a new lowest rank of the resolution, reported as `from: default`.
8. `fugaro engines list` marks the default, or shows "weakest, no default set" beside the engine the fallback picks.
9. `fugaro engines rm` on the default engine is refused, naming `fugaro engines use --none`.
10. `fugaro update` prints one line when a project with no default starts running its weakest engine, and the release notes say so.

## 2. The owner's answers to #6833

Asked and answered 2026-12-25.

1. **`engines rm` reaches the node.** `fugaro engines rm NAME` records the name in a removed list in the project file. The next `fugaro update` drops the engine from the published node and prints one line.
2. **A removed engine stays removed.** The same record stops the repos-file move: `update` skips that engine and says so in one line. `fugaro engines set NAME` takes the name back off the list. Amends D5092.
3. **A stale machine does not overwrite.** Where no merge of the project file ran, `update` keeps the node's engine when the local one differs, and prints one line naming it and `fugaro engines set` to force it. Amends D5103.
4. **The unpublished-edit refusal stays.** "changed here and in the bucket (defaults.engines); run fugaro config pull" is the ordinary layer conflict; no engine-specific path.
5. **An effort-only edit prints a line.** When `update` keeps a node engine's model, `extends`, strength and description because the file holds efforts alone, it names the engine and says its models were kept from the published policy, with `fugaro engines set` to replace them. Amends D5095.
6. **`--effort` copies the node's engine.** `fugaro engines set NAME --effort` on an engine only the node holds writes the node's whole engine plus the new effort, as `--strength` does.

## 3. The follow-ups

Issues #6834, #6835, #6836 and #6837 are addressed as written below. None carries a decision. The merged-catalog `ValidateEngines` check of #6834 goes first: the weakest rule needs unique strengths on the node.

## Considered and dropped

- A `default: true` flag on each engine: it needs a uniqueness check and a second place to read.
- A separate `fugaro engines default` command: a second verb for one key.
- `engines rm` writing the node at once: the only engines writer that would skip `update`.

## Out of scope

- Any change to the escalation ladder's use of `strength`.
- A new confirmation step anywhere.

## Appendix: the issues as filed

## Issue #6833: engines: owner decisions left by engines-one-home (rm, overwrite across machines, effort-only edits)

Product decisions left open by engines-one-home (docs/engines-one-home, landed on `integration/0.50.0`). Each needs the owner's ruling before any code.

1. **`engines rm` does not take an engine off the node** (O1 of the reconciliation). The publish keeps an engine only the node holds.
2. **A removed engine comes back from an old repos file.** Another machine moved `deep` and ran `engines rm deep`; this machine's untouched repos file moves it in and republishes it. The same on one machine: `engines rm deep` before its first `update` is undone by its own repos file. D5092 allows it ("whenever the repos file holds them").
3. **A stale machine can put its old engine over a teammate's on the node** when the project file was never updated (`fugaro project policy publish` writes the node, not the project file) or its merge was skipped (a non-default runs bucket; a config with YAML anchors). `update` names each engine it replaces. Suggested rule: where no merge ran, do not replace an engine the node holds with a different value. (D5103 as amended accepts the overwrite.)
4. **A teammate with an unpublished `engines set` edit is refused** after another machine's `update` cut the block: "changed here and in the bucket (defaults.engines); run fugaro config pull".
5. **`update` keeps a node engine's model, `extends`, strength and description when the file is edited down to efforts alone, and says nothing** (D5095). It cannot tell that edit from another machine's model. Should it print a line?
6. **A bare `engines set NAME --effort` on an engine only the node holds writes an effort-only engine**; `project policy publish` with no hold then replaces the node's engine and drops its models. Should `--effort` copy the node's engine, as `--strength` does?

Sources: #6812, #6802, #6805.


## Issue #6834: update: follow-ups to the engine move (rare convergence edges, printed lines, test gaps)

Follow-ups to `update`'s engine move (#6812, `internal/cli/update_engines_move.go`, `internal/cli/init_policy_migrate.go`). None blocked the landing; each is rare and its refusal names a recovery unless said otherwise.

**Convergence edges**
- A null published `defaults:` conflicts in the layer merge when this file has its own edit (`nodeEqual(nil, null)` is false); the refusal names `fugaro apply --theirs`.
- The published layer holds no engines and every local engine is unrouted: edited here, the layer merge conflicts until a route is added or `apply --theirs`; not edited, the layer stage drops them and "add one with fugaro routing" leads nowhere.
- A teammate removed all of `defaults` while this file has an edit elsewhere: the cut makes `defaults` conflict where the published side would have won.
- The policy stage's `Check` plans before the project file's merge, so a teammate's route removal fails the first run and the second converges. Fix: `takeMergedEngines` on the dry-run merge before the first plan.
- A pick or `extends` taken from the published file can name an engine only that file holds: nothing moves on the first run, the second converges. Fix: also copy the named engine.
- A kill between the seeding write and the config save, where the published layer holds no engines, leaves the engines only in a backup no line named.
- A probe error other than a failed read (the bucket does not open) makes the engines wait with that cause rather than move.
- The merged catalog (node plus local) is never checked with `ValidateEngines`, so a strength tie or a two-level `extends` can reach the node. The normal publish has the same gap.
- The local config's write is not compare-and-swap (`userSave` ignores `old`) and re-renders the file without its comments; a rendered repos file (the fallback) loses its comments too.

**Printed lines**
- The `access` line prints an unvalidated engine and craft name before "route its model with fugaro routing set": gate it as the effort line is.
- `ModelIDProblem` checks only length and whitespace, so a model with shell characters still prints on the unrouted line (not inside a command).
- `named` swaps in a longer fix after the 140 cap: with engine plus model over about 35 characters "fugaro engines set" loses its end.
- A pick line reads "is only in the backup: it names X, which stays", but nothing stays.
- "kept X from this machine's config" can print just before the merge takes the teammate's value.
- The wait line's tail promises the next update when the cause needs `config pull` or `config rollback`; an invalid merge's problem is cut by the cap.
- A block of the wrong type prints only "yaml: unmarshal errors:" (`oneLineCLI` keeps the first line).

**Test gaps**
- The dry run writing nothing (object, generation, file) has no assertion of its own.
- A stale machine and a teammate's change to the same engine through a whole `update`; moving `areas`; a second update with unrouted leftovers; an agent's session through a whole `update`; the shell-file case after the `defaults` cut; a pick that stays when both blocks are cut.
- `TestEnginesOneHomeEndToEnd` compares content on the second update, so a rewrite of identical bytes would pass; the published layer's and the project file's bytes are not compared.
- Open question from E1: the test rig needs two updates to write a default profile (`init_policy_migrate.go`); not checked whether a real installation with no default profile also needs two.


## Issue #6835: engines: follow-ups to the writers, the publish and the launch refusals

Follow-ups to the engines writers and the engine publish (#6805, #6802, #6806). Small; one pull request.

**`engines set` / `engines use`** (`internal/cli/engines_set.go`, `engines_use.go`)
- The `--strength` copy of a node-only engine is refused when this machine's providers serve the copied model and the node holds an effort on it: skip that effort in the copy, as D5101 does.
- `runEnginesWrite` reads the file twice; the compare-and-swap covers only the second read.
- `TestEnginesSetStrengthCopiesANodeOnlyEngine` does not pin the copied effort.
- Stale wording: `reasonEngines` / `reasonEngineAreas` in `writers_labels.go`, and `craftEffortWrite`'s `what`.

**Publish and effort stage** (`project_cmd.go`, `update_effort_publish_stage.go`)
- `publishedEngines`' doc comment does not name the effort-only exception.
- `effortPublishWhat`, the stage's Todo and Done text and `docs/design/update-in-flight.md` do not mention an engine the stage adds.
- No test pins the `--json` skip of an added engine.

**Launch refusals** (`recipes_skew.go`, `internal/runner/engine.go`)
- The two `unknownEngineErr` refusals pass 140 characters with a long engine name (144 and 158 at 32). Shorter forms that keep the pins: "--engine %s: none is published; add it with `fugaro engines set`, then `fugaro update`, or drop --engine" and "the pull request's engine %q is not published: add it with `fugaro engines set`, then `fugaro update`".
- `resolveEngine`'s refusal text is pinned by no test and no longer offers another published engine.
- Pre-existing: `engineConfig` drops the policy read error, so an unreadable node reads as "not published".


## Issue #6836: config: hardening follow-ups to the repos-file cut

Hardening follow-ups to the repos-file cut (#6813, `internal/config/layer.go`, `internal/yamledit`, `internal/configmerge`). Hostile bytes come only from operators (D4102); none of these loses data today.

- `cutLayerDefaultsKeys`: with `model_grades` present, `data` is a re-render of the vetted document, not the vetted bytes; return `data` when `layerShape` refuses the parsed tree, so the comment's claim is checked.
- `layerShape` has no depth cap: a deeply nested `preflight` value under 64 KiB can make the fallback render allocate about 300 MB (computed, not measured; `model_grades` reaches the same render).
- `yamledit.RemoveKeyWithOptions` compares no block siblings, so every caller that trusts its nil error shares the gap the layer cut now guards.
- `StripCraftMaxOutput` (`internal/config/craft_max_output_strip.go`) has the same unguarded decode on the publish path: wrap it in `yamledit.SafeDecode`.
- `configmerge.Marshal` and `readsAs` decode with no guard for every caller.
- `dropRetiredGradesBytes` still re-renders with plain `yaml.Marshal`.
- A block the splice cannot cut (multi-line flow, or a block scalar as its last value) together with a literal list item that starts with a space or blank line makes `configmerge.Marshal` error; the file is refused with "field engines not found".
- With a leftover block, a strict-decode error elsewhere in the file reports a line number of the cut text.
- The retired-key note could name `fugaro engines set`.
- No test pins the `layerShape` call in `splicedReadsAs` by itself (a residue that reads equal but carries an anchor).


## Issue #6837: docs: Check 1730 wording and stale engine comments after engines-one-home

Wording follow-ups after engines-one-home. Docs and comments only; run `go test ./internal/cli/ -run Docs`.

**Check 1730** (`docs/gcp-live-checklist.md`, from #6820)
- Step 3 can fail a correct run when nothing can be cut and the published layer holds no engines: say "only what a `stays in the repos file` or `is not moved` line named".
- Step 1's exemptions omit `the next fugaro update moves or cuts its engines` (the repos file changed or was not written during the update).
- Step 2: a long `kept` line is cut by the 140 cap, so its tail may not match the quoted pattern.
- Step 1 is one long paragraph: split it.
- Step 4's summary wording comes from the test rig, not a live update.

**Reconciliation and plan** (`docs/engines-one-home/`)
- D5102's row still says an unrouted engine stays in the repos file: add the exception where the published layer holds none.
- `implementation-plan.md` still says the second update "publishes nothing".

**Comments that still say the project layer or `defaults.engines` for an engine**
- `internal/runstore/engine.go`, `internal/task/task.go`, `internal/engine/engine.go`, `internal/engine/resolve.go`, `internal/localcfg/localcfg.go`, `internal/localcfg/engines_test.go`, `internal/config/engines.go`, `internal/config/engines_validate.go`, `internal/craft/model.go`, `internal/projectpolicy/policy.go`, `internal/cli/update_engines_test.go`.


