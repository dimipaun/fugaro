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
| `breakers.<dependency>` | `state`, `kind`, `opened_at`, `retry_at`, `cool_off_seconds`, `last_error` |
| `counts` | `active`, `landing`, `needs_person` |
| `needs_person[]` | `id`, `reason`, `action` |
| `last_error` | the last error, one line |
| `refused_reissues[]` | `item`, `count` |

## `health_reset`

`requested.<dependency>` is when a reset was last asked for.

## Rules

- A reader ignores a field it does not know.
- An absent `health` means none was ever written, not that the daemon is healthy.
- `reason`, `action` and `last_error` can quote a host: print them as untrusted text.
