# Who a follow-up listens to

**Status: design, awaiting the owner's approval. Nothing is implemented.** Owner: Dimi Paun. 2026-12-29.
Base: `main` at `79d27fe701`.

## Intent

A reviewer comments on a Fugaro pull request, in the conversation or on a line, and the next follow-up acts on it.
That works today only for account IDs someone typed into `followup.trusted`: one more list to maintain. People who
already have a say over the code should count without being listed, and `followup.trusted` should hold only
**additional** people. The design partner is on Bitbucket, so Bitbucket is a first-class case.

## Goals

- No list to maintain for the usual reviewers, on GitHub and on Bitbucket.
- A person who loses access or their role stops being trusted without a second step.
- The report says why each author counted.

## Non-goals (the owner's, 2026-12-29)

- Starting a run because someone commented.
- Turning comments into guidance for other pull requests.
- Reading comments on pull requests merged without a follow-up.

## Anti-goals

- A stranger's comment steering an agent that holds the repository's secrets.
- Publishing the roster (addresses, roles) where a run can read it.
- A Bitbucket token with admin rights.

## The rule

A comment counts when its author matches **any** row for the provider:

| | GitHub | Bitbucket |
| --- | --- | --- |
| Host | write, maintain or admin on the repository | an effective default reviewer (repository, or inherited from its project) |
| Role | a linked Fugaro operator or admin whose grant covers the repository | the same |
| List | `followup.trusted` | `followup.trusted` |

Unchanged, and checked first:
- the pull request's author and Fugaro's own identities never count; with no known PR author, nobody does;
- a public repository still needs `followup.allow_public`;
- which comments are read, their limits, redaction and delimiters.

Also:
- **Bots never match the Host row.** They repeat other people's text. A bot may be listed.
- **On GitHub, the Role and List rows keep today's `author_association` check** (owner, member or collaborator), so
  someone who left the repository stops counting.
- **`followup.trusted` keeps its precedence**: a repository's own list replaces the project's list. It never removes
  the Host or Role rows.

### Host row: GitHub

`GET /repos/{owner}/{repo}/collaborators/{username}/permission`, once per distinct human author. `permission` is
`write` or `admin` (GitHub maps maintain to write and counts team and organisation grants). The answer's `user.id`
must equal the comment's author ID, so a renamed login cannot match someone else.

### Host row: Bitbucket

`GET /repositories/{workspace}/{repo_slug}/effective-default-reviewers`, once per run, all pages; match on
`account_id`. The published API spec asks only for the `pullrequest` scope, which the token has. The git proxy
(`internal/gitproxy/rules.go`) allows a closed set of calls and must learn this one read, for the run's own repository.

A default reviewer may lack write access. That is accepted: the repository's or project's admins chose them to review.

### Role row: the account map

One map per project, from a person's Google address to their GitHub and/or Bitbucket account ID. The addresses need
not match anything on the host.

- **Stored** at a new node, `config/admin/git_accounts`, beside the roster and behind the same fence (no client token
  reads it). Not a field on the grants node: `access.Decode` refuses a node with an unknown field, so an older binary
  would lose the whole roster. Its reader ignores unknown fields.
- **Written** by `fugaro user link MEMBER --github ID | --bitbucket ID` and `fugaro user unlink MEMBER`, by whoever may
  grant roles. A coding agent's session is refused, as `user grant` is. `fugaro user ls` shows the linked accounts.
- **One account, one person**: an ID already linked to someone else is refused.
- **A link gives nothing alone.** It counts only with a stored operator or admin grant covering the repository. Viewers
  do not count. Implicit admins (GCP owners, budget admins) hold no stored grant, so they need one; `link` says so in
  one line when the person has none.
- **Published** to runs as derived entries in the policy's `followup` block, under a new key: account ID and the
  repositories it covers. No address and no role.
- **Kept current**: `user link`, `user unlink` and every command that changes the roster (`user grant`, `revoke` and
  `offboard`, and `update`'s own roster writes) rewrite those derived entries and nothing else in the policy, and
  `fugaro update` settles them. A policy publish from local config preserves them. If the rewrite fails
  after a revoke, the command exits non-zero and names the command to repeat: a revoke must never look finished while
  the person still counts.
- **Fenced by derivation**: `fugaro update` may add an entry in an agent's session, because a person already made both
  the link and the grant. It writes only what the two stored nodes derive. The publish check that refuses widened trust
  must read the new key, and refuse any entry they do not derive.
- **Workspaces**: every workspace command that changes a linked project's roster (grant, revoke, offboard, project
  link, removal and reconcile) also rewrites that project's derived entries, at once, with the same failure rule. This
  is a new cross-project write in `internal/workspace/memberops.go`. The map stays the project's own: `user link` and
  `user unlink` work on a linked project, where `user grant` and `user revoke` are refused.

## When a host check fails

- **A definite refusal** (a 403 that is not a rate limit, or a 404 on the reviewers list): the Host row matches nobody, the other rows still work,
  and the report and `fugaro doctor` say which permission is missing. A 404 for one GitHub user means only that this
  person has no access.
- **A passing failure** (network, 408, 429, a rate-limit 403, 5xx): three attempts in all, new for these two reads
  because the shared client sends once. Then the run stops, as it does when the
  comments cannot be read. Going on would lose comments for good, because the next follow-up reads general comments
  only from this one's fetch time.
- **Comments left out by a refusal, or before a person was linked, are not read later**, as for any untrusted author
  today; unresolved code threads are. The report says to comment again once the person counts.

## What people see

The report's follow-up section gives each author's reason, for example:

```
Comments used: Ana (3, write access), Raj (1, default reviewer), Mia (2, operator), Lee (1, listed)
Left out: 2 comments by 1 author without access
```

`comments.json` and the run record gain the reason as a new field; no existing field changes.

## What changes on upgrade

- People with write access (GitHub) and default reviewers (Bitbucket) start to count with no opt-in. `SECURITY.md`
  already says anyone who can push can steer the agent; default reviewers are new there.
- `trusted: []` used to mean nobody. It now means nobody extra. There is no switch for "nobody at all".
- An older runner ignores the new policy key and trusts fewer people, never more.
- `### For operators`: run `fugaro update`. Linking accounts is optional.

Residual: an agent using a person's own host account comments as that person, and is trusted as them.

## Approaches

1. **Everything from the host.** No upkeep, but operators who are not default reviewers do not count on Bitbucket.
2. **Everything from Fugaro's roles**, through a map. The same on both hosts, but someone enters every reviewer.
3. **Both, plus the list. Chosen by the owner, 2026-12-29.** The largest build; it covers each host's gap.

Rejected: Bitbucket write access (its permission reads are for repository admins), and matching Bitbucket accounts by
email (the owner: forcing the same email will not work).

## The owner's decisions

- Trust is automatic for people who already have a say; `followup.trusted` is for additional people.
- GitHub write access, Bitbucket default reviewers and Fugaro admins and operators all count.
- The email-to-account map is kept at the project level.
- A role removed by a workspace command stops counting at once.

The rest are proposals: the command names, bots, the association check, the failure rules, no "nobody" switch.

## Before it ships

Live checks, neither done yet. Both run before any building starts:
1. GitHub: an App installation token can read a user's permission. GitHub's page names no permission for it.
2. Bitbucket: the partner's kind of token can read effective default reviewers, directly and through the proxy.

If either fails, that host rests on the Role and List rows, and this design returns to the owner.

## Left to the builder

The derived entries' JSON shape and scope matching (reuse `internal/access`'s), the cap on GitHub lookups per run,
how bots are recognised on each host, and the split into pull requests. Docs to change with the code: `SECURITY.md`,
`docs/design/v1.md` §6.1, `docs/git-providers.md`, `docs/repo-settings.md`, and the `working` and `setup` skills.
