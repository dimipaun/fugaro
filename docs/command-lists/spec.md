# Spec: a workflow command is a list of lines

Owner, 2026-12-11. From issue #5262 and the comment on it.

## Goal

A workflow's command in `fugaro.yaml` (`commands.build`, `test`, `lint`, `fix`, `render`, `probe`) is a list of lines, run in sequence, stopping at the first that fails. A single command is a one-item list. The string form goes.

```yaml
workflows:
  default:
    commands:
      build: [make]
      test:
        - python3 -m venv /tmp/venv
        - /tmp/venv/bin/pip install --quiet -r requirements.txt
        - /tmp/venv/bin/python -m pytest tests
```

## Why

Real test commands chain several steps with `&&` and pass 200 characters on one line. The only way to break one up today is a folded scalar (`>-` with `&&` at each line end), where a missing `&&` silently turns two steps into one command's arguments, and a literal block (`|`) without `set -e` keeps going after a failed step. A list says "sequence, stop on failure" directly, and one shape is simpler to read, validate and document than "string or list".

## Scope

1. **Shape.** The six keys take a non-empty list of non-empty, single-line strings, in `fugaro.yaml` and in a project-layer profile's `commands`. A string is refused. `rerun_failed.command` stays a string, because it is a prefix that each `{id}` is appended to.
2. **Running.** The loader joins the lines into one shell string that runs each line in the same shell, stops at the first failure, keeps `cd` and `export` across lines, and cannot let one line's trailing `#` comment or `&` swallow the next (for example `{ a\n} && { b\n}`). Every reader after the loader keeps the string it has today: runner, gate, image local test, the verify settings.
3. **Validation.** `fugaro validate` and the schema refuse a string, naming the one-line fix (`build: make` → `build: [make]`). The `./script` existence check looks at every line, not only the first.
4. **Wire.** The published policy and every other document a separately deployed binary reads keep carrying a string: `config publish` normalizes before it writes. No wire format changes.
5. **Migration.** `fugaro update` rewrites the local project layer's string commands to one-item lists. It cannot rewrite a repository's own `fugaro.yaml`: `doctor`, `update` and a run's bootstrap name each repository whose file still uses a string, with the line to change.
6. **Docs.** The schema, the `setup` skill, `docs/` and the website show only the list form.

## Constraints

- `fugaro update` is the whole upgrade (CLAUDE.md hard rule). A repository's own file is the one thing `update` cannot change, so reconciliation proposes how far `update` goes (naming each repository, or opening the one-line pull request itself) and how a run launched before a repository's file is fixed fails: at launch, with the fix, never mid-run.
- Order across binaries: a repository whose file already uses a list must not reach a job image whose runner still decodes a string. Reconciliation finds what enforces that order.
- Runs in flight are untouched by the change and by `update`.
- No prompt anywhere (no-prompt-policy).

## Out of scope

- Naming the failing line in the run's report (each line as its own `sh -c`).
- `image.setup`, which is already a list.
- `rerun_failed`.
