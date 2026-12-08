# Test labels: the grammar and the shapes

The file-level labels of [implementation-plan.md](implementation-plan.md)'s stage
2, and the interfaces T2 builds on. A label names an area (`doctor`, `budget`),
not a test's identity; a file may carry several.

## The directive

A `_test.go` file carries its labels in a `//fugaro:labels` comment:

```go
package cli

//fugaro:labels doctor,budget

import "testing"
```

- It is a line comment on a line of its own, after the `package` clause and
  before the file's first declaration. Above the package clause it would be a
  package doc comment, and `gofmt` does not leave one; anywhere else the parser
  refuses it.
- Labels are comma-separated, `[a-z][a-z0-9-]*` (a lowercase letter, then
  lowercase letters, digits and hyphens). A directive names at least one.
- `ParseFile` reads a file's labels, sorted and without duplicates.

The label `core` means the file always runs. It is a label a file carries; it has
no entry in the map.

## The map

`docs/test-labels/map.json` records the packages that opted in and the source
paths each label covers:

```json
{
  "version": 1,
  "packages": ["internal/cli"],
  "labels": {"doctor": ["internal/cli/doctor*.go"]}
}
```

- `packages` lists the packages whose every `_test.go` file must carry a
  directive. A package not listed is selected whole, as today.
- `labels` maps a label to the source globs it covers. A glob is
  repository-relative; `*`, `?` and `[]` match within a segment and `**` spans
  segments.
- `core` is not a map key; `LoadMap` refuses it.
- `LoadMap` reads and validates the map (version, label names, repository-relative
  paths) and refuses a field this build does not know.

## The check

`Check` reports, for a tree and a map:

- a glob that matches no file;
- a label the map names that no test file carries;
- a label a test file carries that the map does not name (`core` excepted);
- a `_test.go` file of a package listed in `packages` with no directive;
- a directive the parser refuses.

## The selector's output

T2's selector prints one line per package — the package, then the filter:

```
./internal/cli -run '^(TestA|TestB)$'
./internal/runner
```

A package with no test to select is not printed; a package selected whole is the
bare package, with no `-run`.
