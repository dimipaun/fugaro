# Context spike (Check 732, task Z0)

Status: the owner's own answers, 2026-11-24, re-run 2026-12-08 (the re-run supersedes where they differ), no transcript kept. Fields marked `UNVERIFIED` are open.

## U3: five-hour and weekly limits per token (machine reading)

- Route: `GET https://api.anthropic.com/api/oauth/usage` with the session token (token not recorded here)
- HTTP status: 403
- Result: **not readable by this route** (a 401, a 403 or a document without the windows is U3's finding)
- Windows: none
- Within Anthropic's terms to read this way? Yes, within terms (owner's answer); the route still refuses it.

## U1: context fullness, and an injected `/compact`

- What the screen / status line shows about how full the context is: the status line shows the 5h and 1w usage windows (1% and 80% on 2026-12-08), not context fullness; `/context` reports fullness when run (owner).
- Does a hook or status line receive the context fullness? UNVERIFIED (owner unsure)
- `/compact` injected while the session was idle: queued (owner, 2026-12-08; was reported honoured on 2026-11-24).
- Another slash command injected while idle: queued (owner).
- Evidence (what you typed, what you saw): owner saw the command in the queue, waiting (2026-12-08); no transcript kept.

## U2: the auto-compact threshold

- Is the built-in threshold configurable? Yes (owner, 2026-12-08; was reported no on 2026-11-24). UNVERIFIED: no key named.
- Where does that setting live (file, key, flag, env)? A file; the key is UNVERIFIED.
- Evidence: owner's answer, 2026-12-08: "it's a setting"; no transcript kept.

## What waits on this

Z1 (the gauge's source), Z2 (the compaction's mechanism) and Z3 (the meter's route).

## Capability list for Z1-Z3

- Context fullness: reachable by running `/context`; the status line shows usage windows, not fullness; whether a hook receives it is UNVERIFIED.
- Injected slash commands while idle, `/compact` included: queued (the 2026-11-24 "honoured" is superseded; UNVERIFIED which is right).
- Auto-compact threshold: configurable in a file, key UNVERIFIED.
- Five-hour and weekly limits: not readable by machine (HTTP 403 on the usage route, again on 2026-12-08), though a machine reading is within the terms; the status line shows them to a person.
