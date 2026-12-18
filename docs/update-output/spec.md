# Spec: `fugaro update` output a human can read

## Problem
The 0.43.0 update output (owner's paste) is a debug log: messages printed several times (Bitbucket-token warnings ×3, the history image line ×5, the `project:` header ×4), full image references (~150 chars) ×6, nested `image refresh` output leaking (`step 2, base:` and empty step 3/4 lines), raw Terraform `Plan: N to update.` lines and internal re-plan notices, status lines cut off mid-sentence, three glyph styles with no explanation, no colour, no ending or summary.

## Requirements
R1. Three levels of output: one line per stage on screen; a summary at the end; full detail in a log file whose path the summary prints. `--verbose` streams the detail.
R2. One line per stage, updated in place on a terminal: a spinner while it runs, then ✔ changed (green), · nothing to do (dim), ⚠ warning (yellow), ✖ failed (red); the name, a short result written for people (never a cut-off detail string), the duration. Stages fold into about 6 groups the user cares about (Preflight, Infrastructure, Images, Credentials & policy, Repositories, This machine); stages with nothing to do collapse into a count.
R3. Images are named short on screen (`base 0.43.0 @b6982a7`); the full reference goes to the log.
R4. A warning prints once, with its count, and says what to do or that nothing needs doing.
R5. A nested command (image refresh, plugin install, terraform) runs quietly and hands back one result line; no repeated project header.
R6. A summary at the end: from→to version, project, total time, runs in flight; one line per group with state and result; a "To do" list re-checked at the end, so advice the update itself already acted on never shows; the log path.
R7. A long step shows progress (the catalog rebuild: per image, n/N, elapsed).
R8. A test pins a line budget for the whole screen (e.g. ≤12 lines for a repeat update with nothing to do, ≤25 for a version change), next to TestMessagesAreLaconic.
R9. With no terminal or in an agent session: the same structure, no ANSI and no in-place redraw. `--json` stays as it is.

## Bugs seen in the same run (file and fix)
B1. Before any stage runs, update warns `run fugaro image build <entry>` for three catalog entries, then rebuilds them itself (16m18s). The advice is false and names a second command (breaks the update HARD RULE).
B2. The local config diff writes `project_config_generation` back to an older number (1797598943054950 → 1797492680244632): either the diff is printed backwards or the pin really went back. Unverified.

## Also seen (performance a user notices)
P1. "Checking for runs in flight" took 2m10s.
P2. The installation root was planned 3 times ("terraform.tfvars.json moved since this run planned it: planning it once more").
