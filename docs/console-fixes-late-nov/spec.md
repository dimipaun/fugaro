# Fugaro Console Fixes Spec (Late Nov 2026)

## Goal

Fix the console issues found in late November 2026: an over-prominent halt button, a graph that never loads, inconsistent edit patterns, a broken coordinator tab, and a CLI listing that flooded the Cloud Run API.

## 1. Halt fleet button

- Remove the big red halt fleet button from the top-right corner.
- Add a burger menu in the header and place halt fleet there as an action.
- Halting the fleet requires a confirmation dialogue stating how many jobs will be stopped.
- Rationale: halting all jobs is rare and should not be a prominent, easy-to-hit control.

## 2. Graph view: present and near future only

- Today the graph never finishes loading; it appears to fetch and draw every node ever created.
- Default view shows only in-progress, blocked, ready and to-do tasks.
- Done tasks are hidden by default, or collapsed into a single "N done" node that expands on demand.
- Along any chain, show the current task plus the next three steps; collapse the rest into an expandable "+N more" node.
- The server or data layer returns only this window. Never ship full history to the client and filter there.
- Expanding done or far-future nodes fetches them lazily, in pages.
- Acceptance: the graph renders in under a second on a project with thousands of historical tasks.

## 3. Consistent edit pattern

- Every editable setting uses the same pattern: a read-only display with an edit button that opens a dialogue.
- No inline edit boxes anywhere in the console.
- The license key in the project section switches from its inline edit box to this pattern.
- The settings edit dialogue needs a proper layout: clear labels, aligned fields, sensible input widths, help text where needed, and validation errors next to the field. A visual redesign may come from Claude Design based on a screenshot.

## 4. Coordinator tab

- The tab currently loads nothing and claims the CLI version is unsupported while reporting 0.30.5, the latest version.
- Fix the version check: compare versions semantically, not as strings, and check against the correct minimum version from project settings.
- Version mismatch messages must state the installed version, the required version, and what to do.
- Never block the tab when the installed version meets or exceeds the requirement.
- Add a test covering versions such as 0.30.5 versus 0.4.0 and 0.9.0.

## 5. Cloud Run API usage (run ls regression guard)

- `fugaro run ls` recently issued calls for every historical run, in a loop, reaching 6,000 to 8,000 Cloud Run calls per minute and causing 429 quota errors that blocked new jobs. It is fixed; this section prevents a repeat.
- Listing active runs must use a server-side filter for running executions, never enumerate history.
- Any polling or watch mode uses a minimum interval, caching, and exponential backoff on 429 responses.
- Add a call budget check in tests: listing 40 active runs must take a small, bounded number of API calls regardless of history size.
- The console must use the same efficient path, not its own enumeration.

## Acceptance criteria

- Halt fleet is reachable only via the burger menu, with confirmation.
- The graph loads in under a second and shows only the present and near future by default.
- No inline edit boxes remain; the license key uses the dialogue pattern.
- The coordinator tab loads on the latest CLI.
- No console or CLI path makes API calls that scale with historical run count.
