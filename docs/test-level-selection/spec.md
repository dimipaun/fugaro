# Test-level selection: a run's verify step runs the tests its change can reach, not the package

## Problem

A run's verify step runs `commands.test` of `fugaro.yaml`, narrowed to the packages a diff reaches (`scripts/ci-affected`, `docs/ci-affected-tests`). Narrowing stops at the package. `internal/cli` alone holds most of the suite (about 25 minutes in full), so a change confined to one area of it (the doctor screen, run 5046 on 2026-12-08) still runs about 40k tests in 24 minutes, and a failure unrelated to the change (a read map out of date on main) fails the run. CI runs the whole suite on every push and stays the merge gate.

## Goal

A run's verify step runs the tests the change can reach and no more, with a fail-safe that a doubt runs more, never less. The owner's wording: "attach labels to tests and select tests by labels".

## Stage 1: the stopgap (brief-scoped verify)

A launch may scope its verify step: a task whose brief names the area it is confined to carries a `-run` filter (and the packages it applies to), and the runner uses it in place of `commands.test` for those packages. Any changed file outside the named packages, any shared file (a list the repository's config names), or a diff the scope does not cover falls back to the selector's whole-package run. The scope is the launcher's claim: CI still runs everything. The run's record says which scope ran. Measure how often a scoped run misses a failure CI finds, over the first weeks, before stage 2.

## Stage 2: test labels

1. Labels live on test files: a `//fugaro:labels a,b` directive in the file's first comment block of a `_test.go` file. A test inherits its file's labels; a file with no directive carries none.
2. A committed map from source paths (globs) to labels, beside `docs/ci-affected-tests/read-map.json`, written and checked by a generator the way the read map is.
3. The selector, for a diff, runs per package: every test in a changed `_test.go` file; every test in files carrying a label that a changed source file maps to; every test in files labelled `core`. It emits a `-run` regex per package.
4. Fail-safe: a changed source file with no map entry runs its whole package (today's behaviour); a package with an unlabelled test file and a changed source file the map cannot place runs whole; the selector never selects fewer than the read map and the reverse import graph already do outside the labelled packages.
5. A check that every `_test.go` file of a package that opted in carries a label, and that a label named in the map has a file.
6. A nightly full run reports any test that failed in the full run but would not have been selected for the commits since the last green night (a wrong map entry), as a finding.

## Out of scope

Per-test labels, coverage-based mapping, changing CI's own runs, any change to what the merge gate runs.

## Open decisions

File-level against per-test labels; who owns the path-to-label map; the shared-file list of stage 1; whether a label on a file may be inferred from its name for the first pass.
