# Contract: the launch route

`POST /v1/launch` on the credentials service. Declared in `internal/identitywire/launch.go`; the route row admits the
person, service-account and orchestrator classes, and refuses a job, build, review or verifier caller (D4605).

## Request
`LaunchRequest{slug, run, profile, entry, timeout_seconds, services, slip, person_slip, resumes, attempt, probe}`.
Every field is a name, a bound or a public handle: there is no command, `args`, env or job name (D4607).

| Field | The service checks it against |
| --- | --- |
| `slug`, `run` | `task.ValidRunID`, and the `task.json` it reads once, with its generation |
| `profile`, `entry` | non-empty; the job they name must satisfy `profileJobMapped` for the repository |
| `timeout_seconds` | positive and at most the installation's `MaxRuntime`; refused, never clamped |
| `services` | the closed set `postgres`, `redis`, `firebase` |
| `slip`, `person_slip` | the slip-id shape; `slip` must be one granted to this caller for this run |
| `attempt` | `AttemptID.Valid()`; the orchestrator class must send it and it must be a recorded, unstarted attempt |
| `resumes` | orchestrator only |
| `probe` | answers `admitted`, starts nothing |

## Response
Success: `{execution, job, log_url}`. A probe: `{admitted}`. A refusal is `{type, message}` with the closed types
`not_admitted`, `no_scope`, `bad_ask`, `no_title`, `launched`, `not_deployed`, `rejected` and the non-refusal
`unknown`. The message is `the credentials service refused the launch: <reason>; nothing started`, the reason fixed per
type (`identitywire.LaunchReason`), under 140 characters.

## What each side may rely on
- Caller: a refusal is final, no retry loop. `rejected` and `not_deployed` drop its claim. `unknown` keeps it and
  points at `--retry`. It never reads a ticket from an answer.
- Service: one POST per run starts at most one execution; every verified call writes one audit line with no ticket,
  slip or caller text.
- Until the service mounts the route (SV1) it answers `not_served` (503); a release behind answers 404. Both mean
  `this installation can't take launches yet: run fugaro update`.
