# Contract: editing a person's own pools

D5130. Types: `internal/credsvc/personalpool_edit_wire.go`.

## Wire

`POST /v1/pool/personal/edit` (`PersonalPoolEditPath`), JSON, the launcher class alone. The body names no owner and carries no value.

Request, `PersonalPoolEditRequest`:

| `op` | `pool` | `to` | `rule` | `members` |
| --- | --- | --- | --- | --- |
| `add` | the pool | none | optional | the members to add |
| `remove` | the pool | none | none | the members to take out |
| `rename` | the old name | the new name | none | none |
| `move` | the pool left | the pool joined | none | the members moved |

Answer, `PersonalPoolEditAnswer`: `{"pools":[…]}`, the edited records (`PersonalPoolRecord`) as they now stand.

## The service

- Refuses an unknown `op` and an unknown field (the wire reader checks only these).
- Refuses a field its `op` does not take, a missing or invalid `pool` or `to`, `to` equal to `pool`, an unknown rule, a member listed twice, and a `remove` or `move` with no member.
- Keys everything on the verified subject. It reads the caller's records, applies the edit and writes conditionally on what it read, in three attempts.
- Each edit is one conditional write of `creds/personal_pools/<id>` (a rename of a designated pool is the exception, below). Records it does not edit, unreadable ones included, keep the bytes that were read.
- Refuses, as the old routes do, another person's container, a run identity and a service account.
- A name the project publishes is refused as the pool joined or taken, never as the one left: a hidden pool can still be edited out of and renamed.

Per op:

- `add` creates a missing pool, which needs at least one member. With `rule` and no `members` it changes a pool that exists. Two adds at once keep both members.
- `add` of a member already there changes nothing.
- `remove` and `move` refuse a member the pool does not list. Removing the last member leaves the pool, answered as `members: []`.
- `move` names both pools in the request. A missing `to` is refused; a member already in `to` only leaves `pool`.
- `rename` first makes D5122's check: it refuses while a run of the caller's may use the pool, live or paused. The refusal's `message` lists the runs.
  - Designated pool: write the new name beside the old, move the designation, drop the old. No reader sees a designation of a pool that is gone.
  - Repeating a stopped rename finishes it. The new name is the rename's own when it has the old one's members and rule and the designation names either; otherwise it is taken, and `pool rm` clears it.
  - A change made meanwhile that would leave an account in neither name is refused, and both names are kept.
  - Undesignated pool: one write. The designation is read again and moved if it names the old pool by then.
  - A hidden pool (its name is published): the designation stays, meaning the published pool, and no runs are checked.

The old routes are unchanged.

## The client

- Skips a field of the answer it does not know.
- The order of `pools` is not promised: match records by name.
- A service without the route answers 404: run `fugaro update`. That 404 has a typed body (`{"error":"not_found",...}`), so judge the status before the body.
- Commands call `personalPoolEdit(cmd, req)`, which runs the refusals, makes the call and prints the result. It may be given a `move` with no `pool` (`--from` left out); it works the pool out from the caller's list before the call.
- Until it is wired, `personalPoolEdit` refuses with "not built yet" and writes nothing.
