# Contract: the local claim (C1)

D4520, D4527, D4529, D4533, D4539. What the service, relay, launcher and runner of a local run may rely on.

## Wire

- `identitywire.TicketRequest.placement` and `identitywire.Record.placement`: absent is the cloud, `local` is the person's machine. Any other value is refused. A cloud ask sends no member, so an older service reads it unchanged; it refuses a local ask (strict decoding).
- `identitywire.ClassLocalRun` (`local_run`): a later call of a local record. No entry of `identitywire.Routes` admits it.
- Refusal code `run_ended` (`credsvc.ErrorRunEnded`, `gateway.ErrorRunEnded`): the run's outcome is written.

## Policy

`local_runs` on the published project policy: `{"mode": "off"|"no-secrets"|"all", "repos": {<canonical repo, escaped>: <mode>}}`. Absent is `off`. A repository entry only tightens. Read it through `projectpolicy.Policy.LocalRunsFor(repo)`. The policy version does not move.

## Routes of a local record

`credsvc.LocalRunRoutes()` is the list; `credsvc.LocalRunRoute(path, mode)` is the test.

| Constant | Note |
| --- | --- |
| `identitywire.ClaimPath` | |
| `credsvc.StorageTokenPath` | |
| `credsvc.MintPath`, `ContextTokenPath` | |
| `credsvc.SlipClaimPath` | |
| `credsvc.MessagesPath`, `CountTokensPath` | |
| `credsvc.ProviderRoutePath`, `ProviderCountTokensPath` | |
| `credsvc.WorkspaceKeepWarmPath` | |
| `credsvc.BitbucketProxyPrefix` (`gateway.GitProxyPrefix`) | a prefix; `.` and `..` segments refused |
| `credsvc.RunProjectsPath` | |
| `credsvc.FollowUpTrustPath` | |
| `runstore.PausePath` | |
| `credsvc.WorkflowSecretsPath` | mode `all` only |

Every other route refuses a local record: `SignPath`, `VerifyPath`, `SlipPath`, `GitHubReadPath` and `MergeMintPath` among them.

## What each side may rely on

- **Service:** a local record is written only for a `person` whose repository's mode is not `off` and whose published credential route moves no kind to a workspace. Its ask names `profile_job` (mapped as for a cloud ask) and no `account` or `job`; the record names no job account and expires at the launch's timeout. Its claim is the ticket, the nonce and the record's person at the door, with no job token; every call must carry that person at the door.
- **Relay:** it forwards the listed routes to its own project's service with the person's ID token at the door, and no other path. It refuses a request carrying a header of `credsvc.LocalRunRefusedHeaders()` (`HeaderPersonProxy`, `HeaderPersonIdentity`, `HeaderBuild`) and, on every route but `ClaimPath`, one with an empty `HeaderRunIdentity`. The mode is the service's to enforce.
- **Launcher:** it sends `placement: local` only for a local placement, and treats an older service's refusal as a cloud placement.
- **Runner:** it calls only listed routes, attaches no job token, and exits on `run_ended`. T3: `jobName()` (`internal/runner/projectjob.go`) must take the `backend.DeployedJobEnv` branch for a local execution, where `ExecID.Job` is the machine.

## Not covered

In 0.47.0 a repository served by a workspace's credentials service is refused local runs (owner ruling): the relay forwards to the project's service only.
