# Contract: the launch route

`POST /v1/launch` on the credentials service. Declared in `internal/identitywire/launch.go`; the route row admits the
person, service-account and orchestrator classes, and refuses a job, build, review or verifier caller (D4605).

## Request
`LaunchRequest{slug, run, profile, entry, timeout_seconds, services, slip, person_slip, resumes, attempt, backend, docker, probe}`.
Every field is a name, a bound or a public handle: there is no command, `args`, env or job name (D4607).

| Field | The service checks it against |
| --- | --- |
| `slug`, `run` | `task.ValidRunID`; the `task.json` it reads once, with its generation, must carry the same slug and run |
| `profile`, `entry` | non-empty; the job they name must satisfy `profileJobMapped` for the repository |
| `timeout_seconds` | positive and at most the installation's `MaxRuntime`; refused, never clamped |
| `services` | the closed set `postgres`, `redis`, `firebase` |
| `slip`, `person_slip` | the slip-id shape; `slip` must be one granted to this caller for this run and this profile-job account |
| `attempt` | `AttemptID.Valid()`; the orchestrator sends exactly one of `attempt` and `resumes`, never both, and it must be a recorded, unstarted attempt; no other class sends either |
| `resumes` | a valid run id, checked against the service's own pause record (`checkResume`); orchestrator only. The ask, the slip and the task must name one pause; a person's ask leaves it out |
| `backend` | empty for Cloud Run, or `cloud-batch`, refused unless the published opt-in is `in` ([design](../design/cloud-batch-launch.md)) |
| `docker` | `cloud-batch` only; asks for the VM's Docker daemon |
| `probe` | answers `admitted`, starts nothing |

## Response
Success: `{execution, job, log_url}`. A probe: `{admitted}`. A refusal is `{error, message}` (credsvc `WireError`), the closed type in `error`:
`not_admitted`, `no_scope`, `bad_ask`, `no_title`, `launched`, `not_deployed`, `rejected`, `resume_refused`,
`launch_held` and the non-refusal `unknown`. The message is `the credentials service refused the launch: <reason>; nothing started`, the reason fixed per
type (`identitywire.LaunchReason`), under 140 characters.

A run refused for what its orchestrator intent says is a `no_scope` with the cause in `reason`, one of
`identitywire.IntentReason`'s words; the message and the audit line say that cause. The type stays one every release
knows, so an older CLI drops its claim. The rule is in `docs/orchestrator-reliability/state-v10.md`.

A resumed run is signed its paused run's recorded context repositories, only while the pause names this run, is not
cancelled, the task asks for no more, and `allow_repos` (and a person's viewer role) still admits each. Otherwise the
launch is refused: `resume_refused` where the ask holds a slip, `no_scope` where it holds none. An older CLI reads
`resume_refused` as an unknown outcome and keeps its claim and its task. A database read that failed is a 503 where the
ask holds a slip; where it holds none it is `no_scope`, because an older daemon would keep its claim and its task over
a 503. Every resume's pause is read again before the start, and one cancelled, missing or unreadable is refused with
the same words. So is a resume whose run another caller began.

## What each side may rely on
- Caller: a refusal is final, no retry loop. `rejected` and `not_deployed` drop its claim. `unknown` keeps it and
  points at `--retry`. It never reads a ticket from an answer.
- Service: one POST per run starts at most one execution; every verified call writes one audit line with no ticket,
  slip or caller text.
- The service refuses a roster service account that is also the verifier's or the coordinator's address (O6).
- Until SV1 mounts the route it answers 404, as does a release behind. From SV1 until SV2 it answers `not_served`
  (503). All three mean `this installation can't take launches yet: run fugaro update`.
- A typed refusal answers 400, `launch_held` (new runs are on hold), `unknown` and a stopped or faulted service 503, and a
  success 200 with the execution. A retried `launched` run meets `launched` (400), under a hold too, never a second execution; the ticket is never answered. The launched
  audit line names the slug, the short run and the job in its reason.
- A probe is answered by the same served check as the launch: `not_served` while the start is not served (no issuer, backend, address or mark store, or the switch off), `admitted` only once it is. A typed refusal is never a 403 (the CLI re-POSTs a 403 with a second identity) and never a 404 or 405.
