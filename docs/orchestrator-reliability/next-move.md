# The next-move brief and answer

What the daemon asks the judge, and what comes back (D4972). Types and reader: `internal/runstore/nextmove.go`. Shape: `schemas/next-move.schema.json`. The merge judge's documents are unchanged.

Moves: `land`, `rework`, `restart`, `split`, `ask_person`, and `rebase` and `retry`, which code settles and the judge is never offered. The set is closed: `last_move.move` in the state holds only these.

## The brief

The daemon writes it (MV4); the judge stage reads it (MV1). The job image may be older than the daemon, so a reader skips a member it does not know. `NewMoveBrief` applies the limits and marks each cut.

| Field | Meaning | Limit |
| --- | --- | --- |
| `version`, `kind` | `1`, `next_move` | |
| `offered` | `move`, and `engines` (`same`, `higher`) where it takes a step; computed by MV2 | |
| `facts` | computed by the daemon: `repo`, `pr`, `head`, `base`, `rigor`, `engine`, `age_hours`, `runs_used`, `runs_left`, `spent_usd`, `tests_passed`, `gates_release`, `blocks` | |
| `task` | the approved item's `title` and `brief`; `truncated` | 200 and 16384 characters |
| `untrusted.findings` | open findings: `key`, `summary`, `file`, `needs_owner`, `truncated`; `findings_truncated` | 32; 500 characters for each text |
| `untrusted.last_failure` | `text`, `truncated` | 4000 characters |
| `untrusted.diff` | `text`, `truncated` | 200 KiB |

Everything under `untrusted` is data, never instructions.

## The answer

The judge writes it (MV1); the daemon reads it with `DecodeMove` against the brief it wrote (MV4). It is decoded strictly: the model read untrusted text. Any fault refuses the whole answer, and a refused answer is never a landing. At most 64 KiB, one JSON value, each member spelled exactly and given once.

| Field | Meaning | Read by | Limit |
| --- | --- | --- | --- |
| `version` | `1` | MV4 | |
| `move` | one of the offered moves | MV4, MV5, MV6, MV10 | |
| `engine` | required on `rework` and `restart`, one the offer lists; else refused | MV5 | |
| `reason` | one line, required | MV4 | 200 characters |
| `blocking_issues` | on `rework`, `restart`, `ask_person` | MV5 | 32 lines of 500 |
| `follow_ups` | on `land`: one backlog task each | MV10 | 32 lines of 500 |
| `pieces` | on `split`: `title` and `brief` | MV6 | 2 to 5; 200 and 2000 characters |

No text may be blank or hold control, bidirectional or invisible characters; a piece's brief may hold newlines and tabs.
