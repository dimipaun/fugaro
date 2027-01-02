# Contract: who a follow-up listens to

The shapes C1 settled. Each later task may rely on these and nothing more. An account ID is the one `followup.trusted` takes: GitHub's numeric user ID as a decimal string, Bitbucket's `account_id`.

## The host (`internal/gitprov`)

`Comment` gains two fields, filled by the adapters (T2, T3). Until then they are zero.

| Field | JSON | Meaning |
| --- | --- | --- |
| `AuthorUUID` | `author_uuid,omitempty` | Bitbucket only: the author's UUID, as the host spells it, braces included |
| `Bot` | `bot,omitempty` | the host says the author is an app. False also means "the host did not say" |

`TrustReader` is optional: type-assert the `Provider`. An adapter without it counts nobody by the host.

`HostTrust(ctx, comments) (HostTrust, error)`:

- **The caller** passes only comments whose author is still undecided, never the pull request author's or Fugaro's own. One author may have several. It makes the three attempts.
- **The adapter** asks about each `AuthorID` once, skips bots and authors with no ID, orders and caps them itself, and sends each request once.
- `Reasons`: `AuthorID` to `ReasonWriteAccess` (`write_access`) or `ReasonDefaultReviewer` (`default_reviewer`). An author who is not in it does not count. It may be nil.
- `Refused`: a definite refusal, with no error. One line that names the cause, with no response body; empty when the host answered. `Reasons` found before it stand.
- `NotAsked`: how many distinct authors were past the cap.
- An error is a passing failure. Ignore the `HostTrust` beside it: it never means "nobody".

## The run's question (`internal/creds/followuptrust.go`)

`POST /v1/followup/trust` (`FollowUpTrustPath`), JSON, with the headers of `/v1/bitbucket/run-projects`: `Authorization`, `X-Fugaro-Run-Identity`, `X-Fugaro-Run-Job`.

| | |
| --- | --- |
| Request | `{"ids":["1001"]}`, 1 to `MaxFollowUpTrustIDs` (100) IDs, none empty |
| Answer | `{"trusted":["1001"],"linked":["1001"]}` |

- The run identity names the repository and the host; the request never does.
- `trusted`: linked to exactly one person whose stored grants make them operator or admin there. `linked`: linked to exactly one person, whatever their role. So `trusted` is a subset of `linked`.
- Both hold asked IDs only, in no promised order. The client drops an ID it did not ask about. Absent, `null` and `[]` all mean none.
- An ID of an unknown form is in neither list, and is never refused.
- Each side ignores a field it does not know.
- The answer, a refusal and the audit line name no role, address or person.

| Status | Meaning for the client |
| --- | --- |
| 200 | the answer |
| 404, 405 | the service has no such route: definite, nobody counts by role |
| anything else | a failure: ask again, then stop. A 400 is no IDs, an empty ID or more than 100; 503 is an unreadable roster, map or policy |

## An admin's question (`internal/creds/personcheck_accounts.go`)

One more check on `POST /v1/git/check`, `PersonCheckGitAccounts`:

| | |
| --- | --- |
| Request | `{"check":"git-accounts","repository":"github/acme/app"}` |
| Answer | `{"accounts":[{"id":"1001","handle":"ana","name":"Ana"}],"partial":true,"public":true}` |

- `repository` is canonical (`projectpolicy.Canonical`), with its provider; `github-app` takes `owner/name`. The client refuses any other spelling before it sends, and the service checks again. No `app_id`, no `workspace`: the service finds the App itself.
- `id` is always set. `handle` is the GitHub login or the Bitbucket nickname. `name` is the display name and may be absent. No address, no bot.
- `partial`: people may be missing. `public`: the repository is public, sent only with `partial`. Both true: anyone can be on the list, so a name or handle picks nobody (R13).
- Handles and names are the host's text: compare them as data, print them through `safetext`.
- The client reads at most 1 MiB, room for the service's 2000 accounts.
- `GitAccounts(ctx, repository)` returns `GitAccounts{List, Partial, Public}`. Every error wraps `ErrPersonCheck` and carries the service's sentence, or `the service answered <status>` when it sent none. An older service answers 400, `the call names no check this route answers`.

## The map (`internal/access/accounts.go`)

One node, `config/admin/git_accounts` (`PathAccounts`), which no client token reads:

```json
{"accounts": [{"user": "user:ana@example.com", "github": "1001", "bitbucket": ""}]}
```

- `user` is `access.Member`'s form. An empty or absent ID is no account on that host.
- `ReadAccounts` returns the list and the ETag for `PutIfMatch` (`null_etag` when the node is absent). No node, or no list in it, is an empty map and no error.
- It ignores an unknown field. A `user` that is no member, or an ID that is not its host's form, fails the whole read, and so stops every follow-up that asks. So `WriteAccounts` (T5) refuses what `ReadAccounts` would.
- `followup.ForProvider([]string{id}, provider)` is the test of a host's ID form.
- The writer encodes `accountsDoc`, in the same package. It drops fields it does not know.
- `Holder(provider, id)` returns the one person linked to an ID, as stored. Two people, no one, an empty ID or an unknown provider is `"", false`. One address in two cases is one person (`SameAddress`).
- A link gives nothing alone. Find the person's grants with `access.FindMember`, which ignores case; `Effective` does not.
