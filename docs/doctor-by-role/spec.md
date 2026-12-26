# Spec: fugaro doctor takes the caller's role into account

Issue: #6660.

## Why

`doctor` tells every caller to fix everything. A teammate who only launches and follows runs is told to install Terraform, and to run commands they cannot run. The report should ask each person only for what is theirs to do.

## Goals

- A non-admin's report asks them to do only things they can do.
- A problem that only an admin can fix, but that breaks the non-admin's runs, is still shown.
- An admin's report is what it is today.

## Non-goals

- No change to who is allowed to do what. This is presentation and check selection, never enforcement.
- No new flag, prompt or role, and no new command.

## Behavior

**Role.** The caller's role is the one `fugaro user ls --me` reports. `admin` at any scope counts as admin. `operator`, `viewer` and no role count as non-admin.

**Unknown role** (no Firebase backend, no grants node, a failed or timed-out read) behaves as today. Unknown never hides anything.

**Audience.** Every check belongs to one of three:

| Audience | Meaning | Non-admin's default view | Fails a non-admin's doctor |
| --- | --- | --- | --- |
| everyone | the caller can fix it (CLI, plugin, login, environment, own accounts, checkout) | as today | as today |
| runs | an admin fixes it, and it breaks or degrades the caller's runs | one "ask an admin" block | as today |
| admin | admin housekeeping | not shown | never |

- A check with no declared audience fails a test.
- Checks that only probe an admin's local tools (Terraform) are not run for a non-admin. They are reported as skipped, with the reason.
- The "ask an admin" block states each problem in one line and gives no command the caller cannot run.
- The report says in one line which role it was shaped for, and that `--all` shows everything.
- `--all` shows every finding to every caller. It does not run the skipped tool checks.
- `--strict` follows the same table.
- `--json` only gains fields: the caller's role and each check's audience. Every check that ran is in it, whatever its audience.
- `--offline` and `--plugin` read no role and behave as today.
