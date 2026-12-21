# Reconciliation: Bitbucket project patterns

Checked against `origin/main` at 8809f2efbc, 2026-12-21. Where this document and `spec.md` disagree, this one wins.

## Assumptions

- A1. "Wherever `<ws>/*` is accepted" means every list a repository pattern admits through: the policy's `allow_repos`, the `bitbucket_token` block's `allow_repos` and each token record's coverage, an account's published reach, `project_secrets` and `workflow_secrets` `allow_data_to`, a person's access scope, and `exclude_repos`.
- A2. "In that project" is Bitbucket's answer for the repository (`project.key` / `project.uuid` on `GET /2.0/repositories/{ws}/{repo}`), read when it is needed, never a list stored per project.
- A3. GitHub has no projects in this sense. A project pattern names Bitbucket repositories only.

## What exists

| Need | Already in the code |
| --- | --- |
| One matcher for provider-qualified patterns | `projectpolicy.MatchRepo` / `AdmitRepo` / `ValidPattern` (`internal/projectpolicy/match.go`) |
| The same for owner/name lists | `config.ProjectSecret.AllowsData` → `matchRepoPattern`, `invalidAllowDataToEntry` (`internal/config/project_secrets.go`) |
| A Bitbucket token's coverage rule | `projectpolicy.ValidBitbucketTokenCoverage` (`internal/projectpolicy/tokens_shape.go`) |
| An account's reach rule | `validReachPattern` (`internal/projectpolicy/accounts.go`) |
| A person's grant inside another's | `access.patternSubset` (`internal/access/scope.go`) |
| A repository's project, cached | `bbtokens.ProjectLookup.ProjectOf` (`internal/bbtokens/projectlookup.go`), TTL `ProjectLookupTTL`, evicted on 403/404 |
| Every repository of a workspace with its project key and UUID | `bitbucket.ListRepositories` (`internal/gitprov/bitbucket/list.go`), served to the CLI by the `bitbucket-repositories` person check (`internal/credsvc/personcheck.go`, D4374) |
| A project form, key pinned to a UUID | `exclude_repos` `bitbucket/<ws>/@<KEY>/*` with `exclude_project_uuids` (`internal/localcfg/exclude.go`, D4372) |

## Findings

- **F1 (Gap).** A canonical name has no project: `bitbucket/<ws>/<slug>`. No matcher can decide a project pattern from the name alone. Membership is a Bitbucket read, and only the credentials service holds a Bitbucket token.
- **F2 (Gap).** `AdmitRepo`/`MatchRepo` have about 90 callers in `internal/credsvc` (about 20), `internal/runner` (6), `internal/gitproxy` (2), `internal/infra` (2), `internal/access` (2), `internal/bbtokens` (1), `internal/localcfg` (1) and `internal/cli` (about 35). All are pure string calls with no context. Consequence: a resolver seam is needed, and a caller that is not converted must fail closed (R2).
- **F3 (Rule).** `ValidPattern` deliberately has no segment cap (its comment): `Canonical("bitbucket", "acme/group/app")` is pinned valid, so today `bitbucket/acme/group/*` matches that nested name. Bitbucket Cloud never nests, so no real repository has that name. Consequence: the Bitbucket-only reading (D4741) changes what `MatchRepo` does with a 4-segment `bitbucket/` pattern, and only for names no Bitbucket repository can have.
- **F4 (Gap).** `invalidAllowDataToEntry` refuses anything but exactly two segments ("must be a repository as owner/name"). `matchRepoPattern` matches segment counts. Those lists carry no provider, so `ws/core/*` there can only be read as a project pattern against a Bitbucket repository (R1).
- **F5 (Gap).** `bbtokens.ProjectLookup` asks with a **project** token only, by design (its R2: never a wider credential on a narrower question), and returns the UUID only. Admission needs the project for any repository the installation can serve, including one served by a workspace or repository token, and needs the key until a pin exists (D4746).
- **F6 (Gap).** `access.patternSubset` refuses patterns of different lengths, so `bitbucket/ws/core/*` is not seen as inside `bitbucket/ws/*`. A grant written with a project pattern under a workspace grantor would be refused (R4).
- **F7 (Gap).** `personcheck.go:321` decides "the allow-list names this workspace" with `len(segs) == 3`, so a project pattern would not name its workspace and the listing check would refuse it.
- **F8 (Rule).** "A writer never judges a reader's release": a reader that does not know project patterns matches nothing with one (F3: no real 4-segment Bitbucket name), so it refuses. That is fail-closed, never a silent widening. Consequence: no policy version bump (R6).
- **F9 (Gap).** The runner checks admission before any lease (`runner/project.go`) and again in its git proxy (`gitproxy/rules.go`) and account and pool choice, all locally, with no Bitbucket token (D4744).
- **F10 (Gap).** `update` decides per repository whether a job proxies Bitbucket (`infra/spec.go:1023`, `:2048`) with `AdmitRepo` over the token block. With project patterns that decision needs the project (D4745).

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4740 | Where does a project pattern work? | Admission too: every list in A1 | Enrolment only (`repos add`, `exclude_repos`); admission unchanged | **Admission too**, 2026-12-21, owner: as recommended |
| D4741 | How is a project spelled? | `bitbucket/<ws>/@<KEY>/*`, as `exclude_repos` already ships | `bitbucket/<ws>/<KEY>/*`: on Bitbucket a third segment is the project | **No marker**, 2026-12-21, owner: Bitbucket has no nested repositories, so the third segment can only be a project. *Not the recommendation.* Followed through in R1 and F3 |
| D4742 | What happens to the shipped `@KEY` form? | Still read; `update` rewrites it to the plain form and moves its `exclude_project_uuids` row | Refused once the plain form ships | **Keep reading `@KEY`, `update` rewrites it**, 2026-12-21, owner: as recommended |
| D4743 | Does `bitbucket/<ws>/*` stay? | Yes, nothing migrates | Refuse it; `update` rewrites it into one entry per project | **Stays**, 2026-12-21, owner: as recommended |
| D4744 | How does the runner learn a repository's project? | One call to the credentials service at bootstrap for its repository and each context repository, kept for the run | The launcher stamps `task.json` and the launch route checks it | **Ask the service once**, 2026-12-21, owner: as recommended. No launch path changes |
| D4745 | How does the CLI learn a repository's project? | The existing `bitbucket-repositories` person check, one call per workspace per command | Defer to the service; the CLI cannot say whether a repository is admitted | **Existing listing check**, 2026-12-21, owner: as recommended |
| D4746 | What does a project pattern match on? | The project's UUID, pinned at publish; the key only until a pin exists | The key only | **Pin the UUID at publish**, 2026-12-21, owner: as recommended. A reused key never widens admission |

## Resolutions

- **R1. Grammar.** On the `bitbucket` provider a pattern of four segments, `bitbucket/<ws>/<key>/<repo>`, names repositories matching `<repo>` in project `<key>` of workspace `<ws>`. The workspace and key are literal (a wildcard project is the workspace pattern). The key is written in any case, stored lower-case like every pattern, and compared case-insensitively. In the owner/name lists (F4) the same entry is `<ws>/<key>/<repo>`, and it is read as a project pattern only against a Bitbucket repository; against a GitHub repository it matches nothing. A 4-segment `bitbucket/` pattern never matches by path again.
- **R2. One seam, fail closed.** `projectpolicy` gains a repository's project (`Key`, `UUID`), a resolver interface and an admit function that asks the resolver only when a project pattern is the one left to decide. `MatchRepo`/`AdmitRepo` keep their signatures, and a project pattern never matches in them. A caller that is not converted therefore refuses a repository admitted only by a project pattern, as it does today. Each tier supplies its resolver: the service (R3), the runner (D4744), the CLI (D4745).
- **R3. The service's lookup.** The service reads the repository with the token its selector would serve that repository with (narrowest first), and returns key and UUID. A token that cannot read it means "in no project": the pattern does not admit, and it is never a wider read. The answer is held for `ProjectLookupTTL` and evicted on 403/404, as `ProjectLookup` does. A repository moved out of a project stays admitted for at most that TTL.
- **R4. Subset.** `bitbucket/ws/k/r` lies inside `bitbucket/ws/r'` when `r` lies inside `r'`, and inside `bitbucket/ws/k/r'` likewise. A workspace pattern never lies inside a project pattern.
- **R5. Pins.** The policy node gains `bitbucket_project_pins` (`"<ws>/<key>"` → project UUID), written by the policy publish from the D4745 listing. With a pin, a pattern matches that UUID only; without one, it matches the key, and `doctor` names the unpinned entry. An older reader ignores the field (F8).
- **R6. No version bump.** An older reader refuses what a project pattern admits (F8). `update` deploys the service before the policy is published, so the window is the update itself.
- **R7. Reinterpretation notice.** An entry already published or written in the four-segment Bitbucket shape (or three segments in an owner/name list) changes meaning. `update` prints one line per such entry, saying it now names a project.
- **R8. `exclude_repos`.** `localcfg.ProjectForm` reads both spellings. The update migration rewrites `@KEY` to the plain form and renames its `exclude_project_uuids` row, in place (D4742).

## Considered and declined

- A wildcard project segment (`bitbucket/ws/*/*`): it is the workspace pattern under another name.
- GitLab: not a provider (`config.Providers` is github, bitbucket). A future GitLab, whose groups nest, needs R1's provider rule to stay Bitbucket-only, which it does.

## Open tensions and items

None.

## UNVERIFIED

- U1. That a repository token can read its own repository's `project` (R3 for a repository-token installation). T-S1 settles it from Bitbucket's documentation, and Check 1510 proves it live.
- U2. Which file of the policy stage writes the node (R5). T-U1 names it; `internal/cli/project_policy_managed.go` is the likely one.
