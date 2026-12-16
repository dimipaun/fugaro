# Reconciliation: `repos add` enrols many repositories at once

Checked against `origin/main` at `041657d927` on 2026-12-16. Where this document disagrees with `spec.md`, it wins.

One capability (bulk enrolment); no capability map.

## Assumptions

- A1. "Enrol" means what `fugaro project repos add` does today for one repository with no checkout: the `repos:` entry, its `workflow_images` keys, and the policy and installation stages. Nothing new is enrolled.
- A2. A "pattern" uses the `allow_repos` grammar (`projectpolicy.ValidPattern`): provider-qualified, with `*` inside one segment.
- A3. The archive problem is Bitbucket's. GitHub has an `archived` flag, and an App installation lists only the repositories it was given.
- A4. `fugaro update`'s behaviour does not change (D4370).

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| A pattern admits every repository | `projectpolicy.MatchRepo` / `AdmitRepo`. `repos_view.go` reports a pattern-only repository as `enrolled` |
| The failing row | `reposStatusRowLayerCopyOf` (`internal/cli/project_status.go`) |
| Enrol without a checkout | `reposEnrolmentRemote` (`internal/cli/project_enroll_remote.go`, #5673): it reads `fugaro.yaml` from the remote, for a repository that is already admitted and on shared jobs |
| List a Bitbucket workspace or project | `bitbucket.ListRepositories` (`internal/gitprov/bitbucket/list.go`), used by `project sync --bitbucket --bitbucket-project`. A person types the token, and the read is refused in an agent session (`refuseKeyReadInAgent`) |
| List GitHub repositories | `syncAppRepos` → `creds.ServicePersonCheck.Repositories`, the `github-app` kind of the person check route (`internal/credsvc/personcheck.go`): the App installation's repositories, names only |
| Read many repositories' `fugaro.yaml` | `repofiles.Read`, through the credentials service's read mint (`enrolledProvider`), as `readEnrolledRepos` in `fugaro update` uses it |
| One line per repository | `initflow.RepoLine` with `RepoState`, printed by `printRepoLines` (`internal/cli/update_repos.go`) |
| A project key resolved to its UUID | `bbtokens.(*Verifier).readProject`; `config.BitbucketToken.ProjectUUID` |

## Findings

- **F1 (Exists).** The issue's account is right: `repos status` reports a pattern-admitted repository as enrolled, and the layer-copy row fails because there is no local `repos:` entry. The fix is the entry, which `repos add` writes.
- **F2 (Exists, with a limit).** `repos add` already enrols with no checkout (`reposEnrolmentRemote`), but only for a repository that is admitted and on shared jobs (`infra.SharedRepo`). A repository with its own root still needs its checkout. Consequence: bulk enrolment reads every repository from its remote, and skips one with its own root, naming the single-repository command (R2).
- **F3 (Exists).** `repos add` uses `cobra.ExactArgs(1)`. Its Use line appears in `website/content/cli-reference.md`, which `go run ./ee/clidoc` generates and `ee/clidoc`'s `TestCliReferenceIsCurrent` pins byte for byte. `plugin/skills/working/reference/repos.md` names the command. Changing the argument count changes both in the same task.
- **F4 (Gap).** The person check route answers only `github-app` and `bitbucket-tokens`. The credentials service has no Bitbucket listing, and the only listing in the CLI takes a token from a person. D4374 adds a `bitbucket-repositories` kind.
- **F5 (Gap).** Canonical Bitbucket names have no project segment (`bitbucket/<ws>/<slug>`). `ValidPattern` has no segment cap, and that is deliberate (its own comment, `internal/projectpolicy/match.go`): `Canonical` admits nested names, and a cap once made a published entry unreadable and halted every run. So `bitbucket/ws/core/*` would match a nested name `ws/core/<x>`, never the repositories of a project called `core`. Consequence: the exclude list's project form is a separate syntax, `@<KEY>` (`@` is not a repository character, so it cannot be confused with a name), with its own validation (R6). Capping `allow_repos` is considered and declined.
- **F6 (Gap).** Enrolling N repositories one at a time means N allow-list writes and N runs of the Policy and Installation stages. Each run publishes the whole project document (`publishProjectConfig`). Bulk enrolment writes once and runs the stages once (R3).
- **F7 (Gap).** `ListRepositories` stops at 20 pages of 100 (`maxListPages`) and returns names only. The exclude list needs each repository's project key and UUID (R4, U3).
- **F8 (Gap).** Neither listing reads an archived flag. GitHub's is left out (considered and declined, in the plan). Bitbucket has no such flag, so D4371's exclude list does that job.
- **F9 (Rule).** `runProjectReposEnroll` still asks for a typed confirmation (`confirmTyped`), although `docs/status.md` lists no-prompt-policy as done. Bulk enrolment adds no prompt of its own and keeps the one existing confirmation for the whole batch. The existing prompt is open item O1.
- **F10 (Rule).** `publishProjectConfig` skips the publish in an agent session (`agentMarker`). A bulk enrolment inherits this, as a single one does today.
- **F12 (Rule; found in review round 1).** `reposEnrolmentRemote` refuses a coding agent's session before it reads a repository's `fugaro.yaml`, and `enrolledProvider` does not refuse one itself. A bulk enrolment keeps that refusal and makes it before any listing or read (R1).
- **F13 (Rule; found in review round 1).** `.claude/rules/credentials-service.md` says the person routes act "only on a repository in the inventory", and `VerifyPersonCaller` admits any of the installation's people. The rule does not force a narrower listing: the existing `github-app` kind already returns repositories outside the inventory. But a workspace listing that returned every name would hand a caller private repositories the project does not admit. So, as a tightening this document chose, the new kind returns only the repositories `allow_repos` admits, with a count of the rest, plus every project's key and UUID so that the exclude list can resolve (R4). The owner confirms it in O3.
- **F14 (Gap; found in review round 1).** New top-level project keys need rows in `localcfg.ProjectKeys` (`internal/localcfg/projectkeys.go`). Without them `TestEveryConfigKeyIsClassified` fails, and `ProjectPart` drops the key from the published document. Older readers strip unknown keys (`withoutUnknownKeys`), so adding the keys is safe.
- **F15 (Gap; found in review round 1).** An older service strict-decodes the person check request (`decodeStrict`). It refuses the new kind's `workspace` field as a malformed body before it ever says the kind is unknown, and the CLI must read either refusal as "this service is older" (R4). The strict decode stays: the route is a fail-closed security surface, and the CLI writer can be newer than it, so the CLI names `fugaro update` rather than the route loosening.
- **F11 (Exists).** `repofiles.Read` reads many repositories in one walk and reports each unreadable one by name. Bulk enrolment uses it instead of a loop of its own.

## Decisions

| # | Question | Recommendation | Alternative | Answer |
| --- | --- | --- | --- | --- |
| D4370 | How are many repositories enrolled at once? | `repos add` takes several names and/or patterns, lists through the provider, and enrols in one plan and one publish | `fugaro update` enrols them itself: silently, and every update lists the workspace | **`repos add` takes many**, 2026-12-16, owner: as recommended. `update` is unchanged |
| D4371 | How is a Bitbucket enrolment kept away from an archive project? | `--bitbucket-project KEY` on `repos add`, and a workspace-wide Bitbucket pattern is refused | Put the project in the pattern everywhere, `allow_repos` included | **An exclude list per provider**, 2026-12-16, owner, in their words: "how about we have an exclude list per provider, something like exclude: [`bitbucket/archive/*`]". *Not the recommendation.* The key name `exclude_repos` and the `@KEY` project syntax are this document's reading (D4372). Followed through: no project flag, `bitbucket/ws/*` is accepted, and the excluded repositories are dropped before any read (R6) |
| D4372 | What does an exclude entry name? | The `allow_repos` grammar, plus a Bitbucket project form `bitbucket/<ws>/@<KEY>/*`, matched against the project the listing reports and resolved to its UUID so that a renamed key still excludes | Repository names only | **Project form for Bitbucket**, 2026-12-16, owner: as recommended |
| D4373 | Where does the exclude list apply? | Listing only: bulk `repos add` never lists or reads an excluded repository. Admission is unchanged | Also subtracted from `allow_repos` at launch and in the credentials service, with a policy version bump | **Listing only**, 2026-12-16, owner: as recommended |
| D4374 | Which credential lists a Bitbucket workspace? | The credentials service: a `bitbucket-repositories` person check that uses the installation's stored Bitbucket token, as `github-app` lists the App's repositories. Works in an agent session | The person's token on stdin, as `project sync` reads it; refused in an agent session | **Credentials service**, 2026-12-16, owner: as recommended. *Amended after review:* the premise "works in an agent session" was wrong. The remote `fugaro.yaml` read is refused in an agent session (F12), so a bulk enrolment is refused there, as a single one without a checkout is today. The listing still goes through the service, so no person types a token (open item O3) |
| D4375 | A listed repository that `allow_repos` does not admit | Skipped, with the reason and the fix. The typed pattern only lists; it never widens `allow_repos` | Admit and enrol it | **Skip with a reason**, 2026-12-16, owner: as recommended. *Amended after review:* a listed repository that is not admitted never reaches the CLI. This is a tightening chosen in review, not one the code forces (F13). The skip is one line with their count and the fix, instead of one line per name (open item O3) |

## Resolutions

- **R1. Arguments.** `repos add <repo|pattern>...` takes one or more arguments, each a canonical name or an `allow_repos` pattern (`ValidPattern`). A single exact name behaves exactly as today, including the starter pull request from a checkout. More than one argument, or any pattern, is a bulk enrolment. It is refused in a coding agent's session before any listing or read (F12). `*` stays refused, and `--allow-list-only` takes exactly one argument as today. Exclusions apply to what a pattern lists. A repository named exactly is enrolled even when an exclusion covers it, because the person named it.
- **R2. Outcome per repository.** A bulk enrolment prints one `initflow.RepoLine` per repository listed or named:
  - `done`: enrolled
  - `done`, "already enrolled": nothing written
  - `skipped`, with the reason and the fix: no `fugaro.yaml` on the base branch (no starter pull request, as the issue says); keeps its own root (fix: `repos add <name>` from its checkout); its image is not built (fix `image build <entry>`)
  - `unread`: the read failed, with its cause

  An exactly named repository that is not admitted is skipped, with the fix `repos add <name> --allow-list-only`. Listed repositories that are not admitted, and excluded ones, get no line each: one summary line each gives the count (and, for exclusions, the entries that matched). A repository that is skipped or unread does not stop the others, and the command exits non-zero when it enrolled nothing and at least one line is `unread` or `skipped`.
- **R3. One write for the batch.** The reads and refusals all happen first. Then comes one plan, the one existing confirmation (F9), one write of the local project file holding every new `repos:` entry and its `workflow_images`, and one run of the Policy and Installation stages. The allow-list step writes nothing, because every enrolled repository is already admitted (D4375). The batch is as safe with runs in flight as a single `repos add` (`TestUpdateLeavesARunInFlightRunning`).
- **R4. Listing.**
  - GitHub patterns are listed with `ServicePersonCheck.Repositories(ctx, appID)`, the existing `github-app` check, with the App ID from `projectGitHubAppID`, then filtered with `MatchRepo`. When the project has no single App ID, the GitHub pattern is refused with one line naming the fix.
  - A Bitbucket pattern must name one workspace: `bitbucket/*/*` or `*/ws/*` typed as an argument is refused, naming the form `bitbucket/<ws>/*`.
  - Bitbucket patterns are listed through the new `bitbucket-repositories` check (D4374). It refuses a workspace that no `allow_repos` entry names: no entry whose provider and workspace segments match it under `config.MatchSegment` (so `*`, `bitbucket/*/*` and `*/ws/*` all name it). It refuses a workspace that is not a slug, as `bodyRepoOf` does for a repository, before any call to Bitbucket. It returns every project of the workspace (key and UUID), each with only the canonical names that `projectpolicy.AdmitRepo` admits, which can be none, and a count of the rest (F13). It is bounded as `ListRepositories` is, and the answer is a new field, `bitbucket_projects`, so the existing `repositories` field keeps its meaning.
  - The service picks the bundle token that covers the workspace (U2). A listing that hits the page cap is refused with the count. The kind has its own counter of six answers per hour per instance, separate from the token probes.
  - An older service refuses the new kind, either as an unknown kind or, because it decodes strictly, as a malformed body (F15). The CLI prints the service's sentence with `fugaro update` as the fix: the cause is the service's release.
- **R5. Reads.** The listed and named repositories that are neither excluded nor already enrolled are read in one `repofiles.Read` walk (F11).
- **R6. `exclude_repos`.**
  - **Where it lives:** a top-level list in the project file (`localcfg.Config`), classified as a project key in `localcfg.ProjectKeys` so that it is published with the whole document (F14), and documented in `docs/gcp-setup.md`, where the registry points project-file keys.
  - **Entries:** each entry is provider-qualified (D4371's "per provider"). It is either an `allow_repos`-grammar pattern, or, on Bitbucket only, `bitbucket/<ws>/@<KEY>/*`, which names a project.
  - **Matching:** the first bulk enrolment that lists a project-form entry's key records the project's UUID beside the entry, in an `exclude_project_uuids` map that fugaro writes (D4372). Until then the entry matches by key; once a UUID is recorded it matches by UUID only, so a key later reused by another project is not excluded. When the recorded UUID's project has a new key, the repositories stay excluded and one line names the entry to correct. A project form's workspace segment must be literal (no `*`), so each entry names one project. A stale or malformed row of the map is never refused when the file is read, since that would break every command; it is ignored, and the next write drops it.
  - **An entry that matches nothing:** a pattern-form or recorded entry that matched no listed repository gets one summary line, so a typo (or `bitbucket/archive/*`, which names a workspace) is seen.
  - **Unknown key:** an entry for a workspace listed in this run, whose key matches no project of it and that has no recorded UUID, is refused before any `fugaro.yaml` is read, naming the entry. It fails closed rather than reading an archive. Entries for workspaces not listed in this run are not judged.
  - **Scope:** listing only (D4373). Admission, launch and the credentials service do not read it.
- **R7. Reports.** No `--json` is added. The lines above are the report, and `repos status` stays the read for one repository.

## Open tensions

None.

## Open items

- **O1.** `repos add` still asks for a typed confirmation (`confirmTyped`), although no-prompt-policy is done (F9). It is out of this spec; it is reported for its own fix.

- **O3.** Please confirm the two amendments made in review round 1: D4374 (bulk enrolment is refused in an agent session) and D4375 (listed repositories that are not admitted are reported as a count, because the service returns only admitted names).

## UNVERIFIED

- **U1.** Whether Bitbucket's `/repositories/{workspace}` listing includes `project.key` on each repository. `project.uuid` is already read from that listing (`bbtokens`, `verify.go`), so only the key is unproven. T1 settles it against Bitbucket's API documentation; if the key is missing, T1 reports it and stops.
- **U2.** What a project access token sees when it lists its workspace (only its own project, or a refusal), and therefore which bundle token the service uses for a workspace that holds only project tokens. T3 settles it from the documentation, and Check 1340 proves it live.
- **U3.** Whether BBQL can leave out a project server-side (`project.uuid != "..."`; `bbtokens` already filters with `=`). It is not used: the request carries only the workspace, and the exclude list stays on the client (D4373). This is listed so that a later change does not assume it.
