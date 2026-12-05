# The run identity carries the repository

**Status: plan only; nothing is implemented; no task approved.** Every decision is answered.

**Owner:** Dimi Paun. Reconciled and planned 2026-12-05 against `origin/main` at `cf262c1a3`.

The credentials service learns a run's repository through a table that Terraform renders and the service reads once at start. The plan has the issuer sign the canonical repository into the run identity, after checking that it is canonical, hashes to the slug and is admitted by `allow_repos`, and has the service read it from the verified identity. That removes the table, so there is no apply per repository, a repository covered only by a glob works, and the service and its key bundle deploy with no repository enrolled. It is phased: the table stays as the fallback until one release carrying the claim and one identity lifetime (about seven days) have passed.

| File | What it is |
| --- | --- |
| [spec.md](spec.md) | The spec as received. No typo was fixed |
| [reconciliation.md](reconciliation.md) | Assumptions A1–A2, findings F1–F15, resolutions R1–R6, decisions D3740–D3741, open items O1–O2, UNVERIFIED U1–U7. **Where it disagrees with the spec, it wins** |
| [implementation-plan.md](implementation-plan.md) | Twelve tasks (T1–T12) in six levels, in two phases. Nothing in it is approved |
| [implementation-plan.graph.json](implementation-plan.graph.json) | The plan's graph, as `fugaro plan graph` reads it |

**The owner's answers:**
- **D3740:** the ticket route signs a name only if it is canonical, hashes to the slug and is admitted, as recommended.
- **D3741:** routes with no run identity check the repository with `AdmitRepo` per call, as recommended.

**Numbers reserved:** decisions D3740–D3749 (D3742–D3749 unused; the highest taken before was D3739). Check 1013, owner-run after the release that carries T9 (free on `main`; open pull requests were not searched).

**Replaces:** the unmerged `docs/credentials-dynamic-repo-table` and repository-less plans (R4). The first-key ordering of `docs/provider-routes-onboarding` stays the answer until T8 lands.

**Also in this pull request:** a `docs/status.md` row; see [status](../status.md).

**What waits on something external:**
- the owner's go for each task, and their explicit word at landing (security paths);
- T8 to T11 wait for one release carrying phase 1 and one identity lifetime (R1).
