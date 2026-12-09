# Catalog builds belong to the project

**Status: plan only; nothing is implemented; no task approved.** Spec owner: Dimi Paun (the owner), ruling of 2026-12-08. Checked against `origin/main` at `f5227e1402`.

Every catalog entry is built by the project's one build identity; a repository's Dockerfile is only a source. `fugaro update` rebuilds every stale entry from any machine and leaves no command; `fugaro image build <entry>` works from any directory. Reverses repo-image-removal §2.4 and D1202.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec, as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | Findings F1-F12 and decisions D3810-D3819, none answered yet |
| [implementation-plan.md](implementation-plan.md) | Tasks T1, A1-A3, B1, B2, D1, E1-E3, F1, G1, I1, I2, R1 over five levels |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D3810-D3819 (the highest on `main` before was D3789; `docs/no-repo-credential-tie` is the sibling spec and takes its own block); findings are numbered within this folder; no check number.
