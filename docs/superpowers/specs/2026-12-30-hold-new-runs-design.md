# Hold new runs without halting the ones in progress

Issue [#7539](https://github.com/dimipaun/fugaro/issues/7539). Design of 2026-12-30, read against `origin/main` at `55a045d3db`.

## Why

An admin who upgrades a project, changes credentials, moves a repository or rebuilds images wants no new run to start for a while, and wants the runs in progress to finish. Today the only switch is `fugaro budget kill --all`, which halts both. So the admin messages everyone, twice, and queues go on trying.

## Goals

- New runs stop, for the project or one repository. Runs in progress carry on, publish and open their pull requests.
- Work waits, it does not fail: queued items and paused runs start when the hold ends, with no retry used up.
- A person who is refused reads who set the hold, when and why.
- It works between `brew upgrade` and `fugaro update`.

## Non-goals

- No workspace scope, no list of people exempt from a hold, no scheduled start.
- No better error for renamed `fugaro.yaml` keys: that is a separate change.

## Must never happen

- A hold halts, slows or changes a run in progress.
- A held resume uses up the pause.
- A hold, however long, fails an item or raises a question to a person.
- A forgotten end time blocks a team after it has passed.

## Approaches

- **A. Its own switch beside the kill switch: chosen.** The credentials service enforces it and the CLI checks it early. Runs never read it. It costs a new refusal type and new display.
- **B. A mode of the kill switch.** Less to store. But an older runner reads "on" as halt, an older reader ignores "off", and a hold and a kill could not both be set.
- **C. A published policy setting.** History and rollback for free. But an upgrade disrupts publishing, which is when a hold is needed.

## The command

```
fugaro project hold [--repo [owner/name]] [--reason TEXT] [--for 2h]
fugaro project hold --lift [--repo [owner/name]]
```

- With no `--repo` it is the whole project; a bare `--repo` is this checkout's repository, as in `budget kill`.
- It asks nothing. It needs admin at the scope it changes, through the same gates as `budget kill`. An agent session may set and lift it: lifting raises no cap.
- With no `--for` a hold lasts until it is lifted. Setting a hold again replaces it, which is how a reason or an end time is changed.
- Lifting a repository's hold while the project is held says the project hold still stands.
- It reads a project config with old key names, as `budget kill` does, so it runs before `fugaro update`.

## What is stored

`config/hold/global` and `config/hold/repos/<slug>` in the budget database: `on`, `by`, `at`, `reason`, and `until` (milliseconds; absent means no end).

- A hold is in force when `on` is true and `until` is absent or later than the reader's clock. An ended hold needs no cleanup.
- Lifting writes `on: false` with `by` and `at`, so the node says when the last hold ended: `at` if lifted, else `until`.
- The project's hold and the repository's both apply. When both are in force, the project's is the one named.
- A node that exists and does not decode counts as a hold. A read that fails refuses the launch as an outage, as an unreadable kill switch does.
- The database rules do not change. Admins write with their Google credentials, as for a kill, and a run's token cannot read these nodes.

## Where a launch is refused

**The credentials service is the authority.** It refuses a held repository, before writing anything, at:

1. the launch probe and the launch start;
2. the slip grant, for a first launch and for a resume;
3. the person's own resume route;
4. the ticket route, which Batch and local launches use.

The probe and the start both check because a hold may be set between them. The one exception is a resume already granted: its pause is marked for that run, so its start and its ticket go through. A launch accepted before the hold is a run in progress.

`doctor`'s probe names no repository, so it meets a project hold only; `doctor` reads repository holds from the database. Claiming a slip or ticket already granted, and every call a run makes, is never refused for a hold.

The refusal has its own type, `launch_held`, with status 503 and a fixed message. The CLI reads the names and the reason from the database, so the service puts no text a person wrote in an error.

**The CLI checks first,** before it stores a task or uploads anything, for every launch: runs, follow-ups, retries, reviews, resumes, batches, and all backends. It is separate from the budget pre-check, so `--no-budget-check` does not skip it. The line is, for example:

```
new runs are on hold: "Upgrading to 0.53.0" (dana, 14:05, until 16:05)
```

A long reason is cut to keep the line short; `budget show` has it whole.

## What waits

- **New attempts.** The daemon checks the hold before it commits the attempt, and treats it as a held launch (`orchestrator.LaunchHeld`): no retry is used and no question is raised.
- **Follow-ups and escalations.** One that cannot start for 24 hours is abandoned, or asks a person. Time spent on hold does not count towards that limit.
- **The rest of the cycle.** A hold of either scope stops launches only. Merges, triage, labels and closing pauses go on, and the cycle is not reported as failed. Today a refusal that applies to every launch ends the cycle, so a project hold must not take that path.
- **Paused runs.** A resume checks the hold before it asks for a grant. The deadline after which the daemon asks a person about a paused run is measured from its resume time or the end of the last hold on it, whichever is later; while a hold is in force there is no deadline. The "pause is overdue" warnings follow the same rule.

## Where it shows

`watch`, `runs ls`, `budget show`, `doctor` and the console show the hold, its scope, who, when, the reason and the end. JSON output gains a `hold` field; no existing field changes. `doctor` reports a held launch probe as a hold, not as a broken service.

## The hold `fugaro update` sets

The owner's choice of 2026-12-31, which replaces "`fugaro update` never sets or lifts a hold".

- **Set** on the project, after the count of runs in flight and before the first stage. `--plan-only` and `--print-vars` set none. Reason `fugaro update`, end one hour later, so a killed update cannot block a team for longer.
- **Lifted** when the stages end: done, failed or interrupted. Only the hold this update wrote is lifted; one that replaced it stays.
- **A project hold already in force is left alone** and not lifted. The one exception is a hold whose reason is `fugaro update`: the update lease lets one update run at a time, so it is a dead update's, and this update takes it over.
- **It never fails or delays the update.** A hold that cannot be written or lifted is one warning line.
- A resume that falls due meanwhile waits for the lift. Runs in progress never read it.

Approaches: around every stage (chosen); around the policy and service stages only, which lets a launch meet a half-applied Terraform or image change; no automatic hold, which leaves the step to a person.

Limits: an update longer than an hour outlives its hold. The first update to a release with holds is held for its own CLIs only. A release that needs `fugaro.yaml` edits still needs a person's own hold, because this one ends with the stages.

`fugaro update` prints one suggestion when it leaves repositories to change and no hold is in force, and one reminder with the lift command when a hold is in force and none is left.

## Older versions

- **An older CLI** with an updated service is refused at the probe, with a vaguer message. It may leave a stored task that never started, as any refused launch does.
- **An older CLI launching on Batch or locally** is refused at the ticket route. A launch that asks the service for nothing is not stopped.
- **An older orchestrator** reads the 503 as a service outage and backs off, so with one repository on hold its other launches wait too.
- **An older service** knows no hold, so until the first `fugaro update` to the release that ships this, only CLIs of that release respect one. The release notes say so.

## Tests

- A run in progress under a hold keeps its model calls, leases, pushes and finalize.
- Each refusal point refuses under a project hold and a repository hold, and not after `until`.
- A held resume leaves the pause as it was, and it resumes after the lift with no question raised, also after a hold longer than the run's limit. A resume granted just before the hold starts.
- A held item keeps its attempts and starts after the lift; a repository hold does not stop another repository's item.
- A follow-up and an escalation held for more than 24 hours are neither abandoned nor asked about.
- Under a project hold the cycle still merges, triages and closes pauses, and does not report a failure.
- The command works on a config with old key names, for an admin only, and from an agent session.

## Left to the builder

Package layout, the exact wording of lines within the rules above, how the console draws the hold, and how the work is split into pull requests.
