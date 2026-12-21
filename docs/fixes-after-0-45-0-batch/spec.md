# Follow-ups from the 0.45.0 batch

Owner: Dimi Paun. Written 2026-12-20 from the owner's words: "create spec for issue 6064", the issue below, as filed, unchanged.

## #6064: Follow-ups from the 0.45.0 batch (rebase push guard, pause footer, grade migration edges, URL-leak gaps)

Collected during the 0.45.0 work, none blocking. One line each.

**cloud-skills-plugins**
- Guard the rebase push for readonly_paths (the one unguarded push, F20); an agent resolving a conflict with `git add -A` can carry a read-only change into it.
- The pull-request footer naming restored paths is lost across a pause and resume (needs a run-record field).
- A failed read of the fork-point entry is not pinned by a test; `core.commitGraph=false` in MergeBase has no test.
- A gitlink `fugaro.yaml` at a follow-up's start commit fails every push of that PR; `start == ""` silently turns the guard off.
- Cache: delete a mismatched LFS entry, stream `--batch`, tests for WaitDelay, timeout and boundary.
- Publish refuses a non-object `plugin.json`; bootstrap downloads the pin for review and artifact runs; `Pin.Validate` does not reserve `fugaro`.
- Unproven: hooks from `--plugin-dir` (docker smoke). Owner-run checks 1430, 1431, 1432.

**grade-engines**
- A first publish with no node never migrates grades.
- A previous-release CLI republish drops `strength`; a plain `project policy publish` before `update` drops grades.
- A bare `--strength` does not work on an engine that exists only on the node.
- Removing grades from the layer file at the end of `update` has only a unit test; a layer file that still writes grades loads silently.
- Put the unmigrated grade's model in `--json`.

**one-project-file**
- A refusal inside the merge says "nothing was published" on a pull.
- The seam and project-file comment drift limits.
- The R8 path (a real `update` whose publish is skipped keeps local keys local) has no executed test.
- yamledit's tab-indentation refusal does not exempt block-scalar content, so `config set` refuses a valid file with an indented tab in a block scalar.

**update-output P2b**
- Tests for `fillAudienceFirst`'s guards (agent session, plan-only, a declined Firebase step).
- If the images stage fails after the first apply deployed the verified pin, the local config keeps the old pin until the next update.

**URL-leak and others**
- URL-leak gaps: spaced `--base-url`, two error sites, schemeless userinfo, userinfo before a later `://`, a quoted URL with a space; `review.go` still says `agent.oauth_token`.
- `update --config-only` reads the history image tag.
- The same-second `update-<second>-<pid>` log name is the root of the flake class.
- Console unit tests should run in `ci.yml` (on `console/**` or `internal/cli/**` changes, Linux only).
- The orchestrator-grant docs task.
