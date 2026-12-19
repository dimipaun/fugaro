# Skills and plugins in cloud runs

**Status: plan only; nothing is implemented; no task approved.** Spec owner: Dimi Paun (the owner). Date: 2026-12-19. Checked against `origin/main` at `6deda6ae99`.

A cloud run loads the project's published skill set (skills, plugin commands and hooks) with `--plugin-dir`, pinned at launch; no MCP server starts in a coding run; LFS objects are cached in the bucket; coding runs leave read-only paths alone, and a documented refresh launch rebuilds the graph.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | Capability map (five modules), assumptions A1–A5, findings F1–F23, decisions D4540–D4551 with the owner's answers (D4542, D4545 and D4546 not the recommendation; D4545 amended after review), resolutions R1–R8, O1 settled, UNVERIFIED U1–U6. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Tasks C1, M1, S1–S5, K1, LC1, G1–G5, I1, D1 over four levels; one contract (C1) breaking two edges |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D4540–D4559 (D4540–D4551 used); Checks 1430–1439 (1430–1432 used). The highest in use on `main` was D4489 and Check 1381; open PR #5951 (`docs/doctor-output`) holds D4500–D4509 and open PR #5966 (`docs/local-runs`) holds D4520–D4539 and Checks up to 1422, so this folder starts above both.
