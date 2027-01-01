# Who a follow-up listens to: reconciliation

`spec.md` as amended here; where they disagree, this wins. Checked against `origin/main` at `d9b665528a`, 2026-12-30; F22–F27, D5532–D5534 and R11–R14 at `fd0dfd9846`, 2027-01-01.

One capability, so no module map: each row of the rule only adds people to one trust decision.

## Assumptions

- A1. "Covers the repository" is what the launch gate means by it: `access.EffectiveIn`, with the policy's `allow_repos`.
- A2. A person's reason is per account, not per comment.
- A3. An account ID is the one `followup.trusted` takes today: GitHub's numeric ID, Bitbucket's `account_id`.

## What the repository already has

| Spec concept | What the repository has |
| --- | --- |
| The trust rule | `followup.Trust`, `NewTrust`, `Allows`; `followup.Select` applies it last, after every other reason to leave a comment out |
| Three attempts, then the run stops | `readPRRetrying` with `prAttempts` and `RetryDelay` (`internal/runner/followup.go`) |
| The roster, read by the service | `credsvc.RTDBAccess`, `LaunchScopeConfig` with `ImplicitAdmins` |
| A run asking the service about its own repository | `/v1/bitbucket/run-projects`: `runProjects`, `creds.ServiceRunProjects` |
| Bitbucket project scopes | `serviceProjects.RepoProject`, which only the service can answer |
| The grant command | `newUserPairCmd`, `userPair`, `userPairWrite` (`internal/cli/user_grant.go`) |
| A person asking the service what a host says | `POST /v1/git/check` (`personCheck`, `creds.ServicePersonCheck`), which already lists a Bitbucket workspace's repositories |
| A question only at the owner's terminal | `--ask`, `askAtTerminal` (`internal/cli/managed_ask.go`) |
| Onboarding | `fugaro invite EMAIL --role R` (`makeInvite`) |
| A rate-limit 403 told apart from a refusal | `mergeError` (`internal/gitprov/github/merge.go`) |

## Findings

**The Role row**

- **F1 Wrong.** Copying derived entries into the policy breaks publishing. Any change to `config/policy/shared` makes every other machine's `policy_generation` stale, and `publishPlanFor` then declines its publish. A `user link` on one laptop would block a colleague's update → D5530.
- **F2 Wrong.** "Stops at once" fails with a copy: an older CLI's `user revoke` does not know the key and leaves the person trusted → D5530.
- **F3 Gap.** A grant can be scoped to a Bitbucket project. A run has a resolver only where a policy pattern names the workspace, so it could not always judge the copied entry. The service can → D5530.
- **F4 Gap.** `config.Followup` is one type for `fugaro.yaml`, the local config and the policy, so a new key would also appear in `fugaro.yaml` → D5530.
- **F5 Exists.** The spec is right that an implicit admin needs a stored grant. The service knows the budget admins only from its deployed environment, so one who was offboarded would count until the next `fugaro update` → R4.
- **F6 Wrong.** The spec's report says `operator`, while it also says no role reaches a run. A run's own agent can call any run route → R3.
- **F7 Gap.** The spec lets "whoever may grant roles" link. An admin of one repository could then link a project-wide operator's address to another account and widen trust beyond that repository → R5.
- **F8 Gap.** `user grant` is refused on a project linked to a workspace (`installationMemberRefusal`), and `link` must not be. The spec says so; the shared code does not → R5.
- **F9 Gap.** `localrelay` forwards only `LocalRunRoutes`, so a local run needs the new route listed → R3.
- **F21 Gap.** The roster treats one address in any case as one person (`access.FindMember`), and `EffectiveIn` compares it exactly. A link to `ana@` would miss a grant to `Ana@` → R4.

**The Host row**

- **F10 Gap.** The published Bitbucket answer shows only `uuid` and `display_name` for a reviewer, not `account_id`. A comment carries both, and `gitprov.Comment` drops the UUID → R7.
- **F11 Gap.** `gitprov.Comment` does not say who is a bot. GitHub names it (`__typename`, and `[bot]` over REST); Bitbucket has the type `app_user`, seen in the recorded answers → R6, R7.
- **F12 Exists.** A 403 on this read does not sideline a Bitbucket token: `reactToBitbucket` only drops a cached project lookup.
- **F13 Gap.** With `allow_public`, strangers can fill any lookup cap and push a real reviewer out of it. Bitbucket says `Collaborator` of everyone, and GitHub's private members look like strangers → R3, R6.
- **F14 Wrong.** `Allows` requires `Collaborator` for everyone. GitHub's association can miss a private member, so the Host row must not need it → R2.
- **F15 Wrong.** `fugaro doctor` runs on a person's machine with that person's login. It cannot see what the App or the run's token is refused → R8.

- **F20 Gap.** `gitproxy.DecideIn` serves people every REST call a run may make, so a new call would also widen the person proxy → R7.

**Checks and words**

- **F16 Wrong.** The Bitbucket check "through the proxy" cannot run before the proxy knows the call → D5531.
- **F17 Exists.** GitHub's published API description marks the permission read as open to App tokens, so the risk is smaller than the spec says → D5531, U1.
- **F18 Gap.** The report and the agent's prompt say "outside the trusted list", untrue once a list is not the rule → R8.
- **F19 Exists.** Independent review runs decide by `author_association` alone (`reviewmode.go`). Nothing here touches them.

**Picking the account** (added 2027-01-01)

- **F22 Gap.** `user link` takes a raw account ID, which no admin has at hand, and it is apart from `invite`, where people are added. The map would stay empty → D5533, R11.
- **F23 Exists.** An admin's machine holds no host credential; the service does. Its check route admits the people on a list the last `fugaro update` deployed, which is the project's admins as of then. An admin removed since is still on it, so the check must read the roster too; one added since is not yet → R12.
- **F24 Exists.** GitHub's permissions page lists `GET /repos/{owner}/{repo}/collaborators` under Metadata: read, open to an installation token. The App holds that already → R12.
- **F25 Gap.** Bitbucket's workspace members need the `account` scope. Its permission pages offer it on workspace tokens and not on project or repository tokens. A repository's permission list needs a repository admin → R13.
- **F26 Gap.** Names are self-chosen on Bitbucket. Where people are known only from a public repository's pull requests, a stranger can take the name of a person who is not in the list yet, be the only match, and be linked → R13.
- **F27 Gap.** The route is asked only about undecided authors, so a listed person or a writer would show no link state → R14.

## Decisions

| # | Question | Answer (owner, 2026-12-30) |
| --- | --- | --- |
| D5530 | Copy who counts into the policy, or have the run ask the credentials service? | **Ask the service.** As recommended: F1 to F4 all come from the copy. It drops the spec's "Published", "Kept current", "Fenced by derivation" and the workspace rewrite. "At once" then holds for every command. |
| D5531 | Do both live checks run before any building? | **Bitbucket first only.** As recommended. Check 1850 runs before the Bitbucket task; the rest builds meanwhile, and each host is checked end to end after release. |

Answered on 2027-01-01:

| # | Question | Answer (owner) |
| --- | --- | --- |
| D5532 | Does someone with write access, or a default reviewer, still count when no admin has linked them? | **Yes, marked as not linked.** As recommended. |
| D5533 | How does an admin pick the account? | **By name, plus an `--ask` menu.** As recommended. A console picker is left for later. |
| D5534 | The design as a whole: the service lists accounts to project admins, `invite` and `link` take names, a run records who is linked | **Yes.** It is also the go `.claude/rules/credentials-service.md` asks for before a person route is widened. |

Answered in the design conversation of 2026-12-29 and recorded in the spec: what is out of scope, that all three rows count, that the map is the project's, and that a removed role stops at once.

## Resolutions

- **R1. Order.** List, then Role, then Host, each asked only about authors still undecided. Only authors whose comments would otherwise be used are asked about. No undecided author, no trust question (R14's link question is apart). With no known pull request author, nothing is asked.
- **R2. The association check** stays on the List and Role rows for GitHub. The Host row does not need it.
- **R3. The route.** `POST /v1/followup/trust`, on the verified identity of a run that has a branch, takes at most 100 account IDs and answers those that count, for the run's own repository and its host. The runner asks in as many batches as it needs, so nobody is crowded out. It returns no address, role or name, only which of the IDs count and which are linked (R14), and the report says `Fugaro role`. It joins `LocalRunRoutes`. A review run is refused: it reads strangers' pull requests and has no use for the answer. An ID in a form it does not know counts for nobody and is never refused, or one stranger's comment would stop every follow-up. Residual: a run's agent can learn which account IDs hold a role or are linked here, and can ask without limit, as on the other run routes.
- **R4. Who counts.** An account linked to exactly one person whose **stored grants** make them operator or admin there. The budget admins are not passed to the resolver: without a grant they do not count. The person is found with `access.FindMember`, whatever the case of the address. An ID that two people hold counts for nobody, and so does a person whose address the roster spells two ways. A Bitbucket project no token covers covers nothing; one whose token is throttled, broken or unread is an error. No roster, no map, or an unadmitted repository answers nobody; an unreadable one is an error, never "nobody".
- **R5. The commands.** `fugaro user link user:EMAIL --github ID --bitbucket ID` (either or both) and `fugaro user unlink user:EMAIL`, by a project-scope admin only, refused in an agent's session, allowed on a linked workspace project. Relinking replaces that host's ID. `user revoke` and `user offboard` leave the link, which counts for nothing alone and shows in `user ls`.
- **R6. GitHub.** One permission read per author, at most 50: collaborators by association first, then the newest. Past 50, one `trust_notes` line says how many were not asked about. Bots are never asked about. The answer's `user.id` must match.
- **R7. Bitbucket.** The reviewers are matched on UUID, and on `account_id` where the answer has one. An `app_user` never matches. The proxy serves this read only to runs that may write: a person, a build and a review run are refused.
- **R8. What people see.** The report, `comments.json`, the record and `diagnose` give each author's reasons, and one line for a row that could not be asked, with its cause. This replaces the spec's `doctor` line.
- **R9. Failures.** As the spec says for the hosts: only the refusals it names are definite, and any other status, a 401 included, is asked again and then stops the run. A refusal keeps the reasons already found. The service is treated the same way: three attempts, then the run stops. An older proxy refuses the new Bitbucket call with a 400 (`call_not_allowed`): that is a definite answer too. A service without the route, or a job with no service address, is a definite answer: the Role row matches nobody and the report says why.
- **R10. No version gate.** A new image on an older service, and the reverse, trusts fewer people, never more.

- **R11. Picking.** `--github` and `--bitbucket`, on `user link` and on `invite`, take an account ID, a handle (GitHub login, Bitbucket nickname) or a display name, whole and in any case. A value in the host's ID form is an ID and is never looked up, so a link never depends on the list. None or several matches: nothing is written, and the candidates are printed with their IDs. What is stored is the ID. `--ask` prints a numbered list for each host the project uses and no flag names; an empty answer links nobody. It asks at the admin's own terminal only. `fugaro user accounts` prints the list and who each is linked to. An invitation without an account works and says the person is not linked. Nothing links by itself on a similar name or address. Every link prints the account it linked: ID, handle and name, or the ID alone when one was typed.
- **R12. The list.** One more check on `/v1/git/check`, `git-accounts`, for a caller who is on the deployed list and is an admin at project scope now, by the stored grants or the implicit admins. An admin the last update did not deploy is refused, and the command says to run `fugaro update` or pass the ID. It names one repository `allow_repos` admits. It answers ID, handle and display name, never an address, without bots, at most 2000, and is asked at most 60 times an hour per instance. GitHub: the repository's collaborators. The service does not read the map: the admin's own command joins the two.
- **R13. Bitbucket's list.** The workspace's members, with a workspace token. Where there is none, or it is refused (403 or 404), the people on the repository's latest 200 pull requests: authors, reviewers and participants. That answer is marked `partial`, and the command says newcomers may be missing. Where the repository is also public, a name or a handle is refused and the candidates are printed: the admin passes the ID or picks with `--ask`. There the menu, the candidates and `user accounts` say that anyone may be on this list and to check the ID with the person (F26).
- **R14. Linked or not.** The route also answers which IDs have exactly one holder in the map, whatever their role. The run asks in its trust question, and once more, after everyone is decided, for the authors who count and were not asked about: one request, at most 100, one attempt. It decides nothing: a failure, a service without the route, no service address and an author past the 100 are `unknown`, and none stops the run. The record and `diagnose` show `linked`, `not_linked` or `unknown` for each author who counts. The pull request and the agent's prompt never do, and no address is recorded.

## Open tensions and items

None.

## UNVERIFIED

- **U1.** That an App installation token gets an answer from GitHub's permission read. Settled by Check 1852. If it is refused, the Host row on GitHub counts nobody and the report says so.
- **U2.** That the partner's kind of token may read effective default reviewers, and whether the answer has `account_id`. Settled by Check 1850. If it fails, the Bitbucket task is dropped and the design returns to the owner.
- **U3.** That every Bitbucket bot that comments has the type `app_user`.
- **U4.** Nothing checks that a linked ID belongs to the person: a mistyped one trusts whoever holds it, if they can comment. Picking from a list (R11) makes that less likely; a wrong pick does the same.
- **U5.** Whether a linked workspace project's grant scoped to a Bitbucket project resolves, when only the workspace holds the token. If not, that grant covers nothing here (R4).
- **U6.** That the partner's token may list the workspace's members, and that the pull request list answers participants when asked with `fields`. Settled by Check 1850. Neither blocks a task: R13 falls back, and then to authors alone.
- **U7.** That GitHub answers the collaborators to our App in practice, and whether it gives a display name or only the login. Settled by Check 1852. Without a name, the login is what an admin types; if it is refused, the ID still works.
