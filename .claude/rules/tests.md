---
paths:
  - "**/*_test.go"
---

# Test files

- In a package that opted in to test labels (`packages` in `docs/test-labels/map.json`), a new or changed `_test.go` file carries its `//fugaro:labels` directive on its own line after the package clause. A label names the area the file tests (`doctor`, `budget`), not the file itself, and a file may carry several; `core` means it always runs and needs no map entry. The grammar and the shapes are `docs/test-level-selection/test-labels.md`.
- `internal/testlabels`'s check fails the change that omits a directive in an opted-in package: `go test ./internal/testlabels/ -run OptedIn -count=1`.
