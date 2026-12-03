---
paths:
  - "deploy/terraform/**"
  - "internal/infra/**"
---

# Terraform and the cloud side

- Run `terraform fmt -check -recursive deploy/terraform` before pushing. A missed `fmt` turned main's `terraform` job red after #951.
- In each root under `deploy/terraform/gcp/roots` (`installation`, `firebase`, `repo`, `compute`, `workspace`), run `init -backend=false -lockfile=readonly`, `validate` and `terraform test`, as the `terraform` job in `.github/workflows/ci.yml` does.
- That job's root loop is what CI reaches, and it runs every root under `deploy/terraform/gcp/roots` — `installation firebase repo compute workspace` — so a change to any root is validated where you run it and in CI. `go test ./images/ -run TestCIWorkflowTestsEveryTerraformRoot` holds the workflow to every root in the tree.
- Set `TF_DATA_DIR` outside the tree. `deploy/terraform` is embedded in the Go binary, so a root's `.terraform/` would end up inside it.
- A change to a module under `deploy/terraform/gcp/modules` changes every root that uses it. `installation` uses both `installation` and `project`. Test every affected root, not just the one you meant to change.
- When a module's plan changes, regenerate the golden plans in `internal/infra/tf/testdata/golden` with `scripts/gen-golden-plans.sh`. Never edit them by hand.
- Also run `go test -tags terraform ./internal/infra/...` (it tests the wrapper against a real binary) and `tflint`. Both `tflint` and `trivy` are in this repository's job image, pinned in `mise.toml`, so a run can run them itself: the image bakes tflint's plugin, so `tflint --chdir=deploy/terraform/gcp --init` there needs no GitHub API call — unless the build could not fetch it, which it tolerates, and then the run's own `--init` downloads the plugin.
- `sh deploy/terraform/scan.sh` (Trivy) has to stay clean of HIGH and CRITICAL findings, unless `.trivyignore` justifies one. It runs the `trivy` on `PATH` when there is one — the image's — and images/scan.sh's pinned Trivy image through plain docker otherwise (CI, or a machine with no `trivy` on `PATH`), on the same flags and the same `.trivyignore`, so the two routes report the same findings.
- IAM: list the exact permissions and use the narrowest custom role. Use a predefined role only when it is exactly the surface you need (`SECURITY.md` explains why the credentials service's database role is a custom role).
- `internal/infra/tf/cover.go`'s two tables (`allowedTypes`, `grantRules`) are a **tripwire, not a fence** (D1545, ruled 2026-11-07; `docs/no-prompt-policy/`). A plan naming a resource type, or a role granted to a principal, that the tables do not carry **is applied**: the step prints the rules that fired and they go into that step's audit record, and `fugaro doctor` prints the newest warned record. So a change that needs a new type or a new kind of principal is one nobody refuses for you — add the row on purpose, and say in the PR why the plan needs it. Never widen a table to make a plan pass silently: the widened table is also what stops the tripwire from telling the next reader what nobody classified. What still refuses is the integrity class (a saved plan that changed after the gate, a creation fact that does not say managed, environment injection, the managed configuration rule, the pre-init block refusal, an address named on the command line, the symlink and nesting bounds, the impersonation checks, and the marker checks) and D1551's rule: a delete or replace of a data-bearing type, or of one nobody has classified, refuses.
- Never run `terraform apply`, `fugaro setup`, `fugaro update` or any other live cloud action from an agent run. The owner runs live checks from `docs/gcp-live-checklist.md`.
- IAM, the cover tables and the credentials service's grants are security-sensitive. Get an independent review before merging — under audit-only that review is the **pre-apply control**, because the tables warn rather than refuse and the audit record written afterwards is the only thing left to read.
- Steps an operator must take after a deploy go under `### For operators` in the release notes, in the same PR.
