# The health node

What the daemon says about itself, and how a person asks it to probe again. Types: `internal/orchestrator/health.go`.

| Node | Written by | Read by |
| --- | --- | --- |
| `orchestrator/<id>/health` | the daemon, every cycle | `watch`, `orchestrator health`, the daemon at start |
| `orchestrator/<id>/health_reset` | `orchestrator breaker reset` | the daemon, every cycle |

The subtree's read rule covers both. Clients cannot write either.

## `health`

| Field | Meaning |
| --- | --- |
| `last_cycle` | when the last cycle finished, database clock |
| `breakers.<dependency>` | `state`, `kind`, `opened_at`, `retry_at`, `cool_off_seconds`, `last_error`, `reset_at` |
| `counts` | `active`, `landing`, `needs_person` |
| `needs_person[]` | `id`, `reason`, `action` |
| `last_error` | the last error, one line |
| `refused_reissues[]` | `item`, `run`, `count`, `cause` |
| `waiting[]` | `key`, `item`, `run`, `state`, `since`, `held_by`, `overdue`, `reason`, `ask_since` |

## `health_reset`

`requested.<dependency>` is when a reset was last asked for.

## What the daemon writes

- `last_cycle` moves only on a cycle that finished; `last_error` is that of a failed one.
- `counts.active` is the items `running` or `review`; `landing` stays 0 until landing ships.
- `needs_person` is the open questions that wait on a person, under the item's id where one matches.
- `waiting` is every item the sweep times, in every node. `since` restarts when a hold begins or ends; held work is never overdue. A launch held by an earlier, cut launch of the same run stops counting as held after 24 hours, and is overdue; `ask_since` marks a `since` that counts such a hold.
- `refused_reissues` counts the re-issues the item itself was refused, per run. An outage, a cap, a full project and a claim count for nothing. At three, past the ready deadline, the attempt ends and the item is `failed`; `cause` is what refused it before the run was first told to stop.
- An overdue item asks one `overdue-*` question on the state node, 20 at a time; the daemon closes it once the item moves on. An overdue `review` item is only shown.
- An item in `upstream` waits because its upstream's runs, or the run index, cannot be looked up. After 30 minutes one question asks for all such items.
- An item in `judge` is stopped and has no next move yet: `reason` says why, and `held_by` names an old job image, a cap or an outage.
- Answering the question about a run nothing can read marks its item `failed`.
- A cycle that did not read every node leaves the counts and the list as they were.
- Nothing is written without the lease.
- `retry_at` restored at start is capped at 15 minutes from now.
- A reset request applies once, restarts included (`reset_at`), to a breaker open since before it.
- A dependency name the daemon does not know is not restored.

## Rules

- A reader ignores a field it does not know.
- An absent `health` means none was ever written, not that the daemon is healthy.
- `reason`, `action` and `last_error` can quote a host: the daemon redacts credentials and shortens them, and a reader still prints them as untrusted text.
