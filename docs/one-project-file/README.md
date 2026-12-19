# One project file, identical to the bucket's

**Status: plan only; nothing is implemented; no task approved.** Spec owner: Dimi Paun (the owner).
Date: 2026-12-18. Checked against `origin/main` at `449273308d`.

`~/.config/fugaro/projects/<project>.yaml` becomes byte-identical to `fugaro/project-config.yaml`. The
keys that are one machine's own move to `<project>.local.yaml`, the filters on the publish path go,
and Fugaro's own `*.bak-*` backups are pruned to the newest 10 per file. An amendment renames the
project layer to the project's repo settings (`<project>.repos.yaml`, `fugaro config repos`).

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec, as received; no typo was fixed |
| [reconciliation.md](reconciliation.md) | The capability map (`backup-prune`, `one-file`), findings F1–F25, decisions D4483–D4487 with the owner's answers (all as recommended), resolutions R1–R19, one open item, and §10's rename (D4480–D4482, R20–R23); nothing UNVERIFIED. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Tasks P1, K1, O1, S1, S2, O2–O5 and F1 over six levels (critical path K1, S1, S2, O2, O3, F1), then the rename N1–N3 (not approved); no contract task (a drafted one read as no gain) |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph as `fugaro plan graph` reads it |

Number blocks taken: decisions D4480–D4489 (D4480–D4482 and D4483–D4487 used; D4483–D4487 were D4440–D4444 until 2026-12-19, when `docs/update-output` kept that block); Checks 1380–1389 (1380 and 1381 used). The
highest in use on `main` was D4439 (reserved by `docs/fixes-after-0-43-0`) and Check 1379; no open pull
request held a higher one.
