# Fugaro Console Fixes — December 2026

This spec covers UX and performance problems found in the Fugaro console (Mac Electron app) and, where noted, the CLI `fugaro watch`. Each item says what's wrong and what to build instead.

## 1. Remove the pseudo burger menu

**Problem.** The request was to move the big red Halt Fleet button out of the way. The fix added a custom button that looks like a burger menu. That makes no sense in a native Mac app.

**Required.**
- Remove the custom burger-menu button completely.
- Put Halt Fleet, and any other rarely used global actions, in the native macOS application menu (for example a Fleet menu with Halt Fleet…). Halt Fleet still asks for confirmation.
- If it's cheap to do, add an optional keyboard shortcut. Make sure it can't be pressed by accident.

## 2. Live tab and CLI watch: one flat job list

**Problem.** The Live tab, and `fugaro watch` in the CLI, group running jobs by repo. That's left over from the repo-centric design. Fugaro is project-centric, and a job can span several repos.

**Required.**
- Show every job in a single list, both in the console and in `fugaro watch`.
- No grouping by repo. If repo is shown at all, it's an optional column. A job that touches several repos shows all of them, shortened (for example `api, web +2`).
- Sorting and filtering (status, launcher, recipe, repo) are fine as controls. Grouping is not the default.

## 3. No nested scroll areas

**Problem.** Each per-repo box in the Live tab has its own vertical and horizontal scroll bars, inside a window that also scrolls. It's confusing and hard to use.

**Required.**
- One scroll bar, for the whole window. No inner scrollable boxes anywhere in the console.
- No horizontal scrolling. Long values are cut short with an ellipsis, and the full value appears on hover or in the job detail.
- Apply this rule to every tab, not only Live.

## 4. Graph tab: instant switch, fast load, usable view

**Problems.**
- Clicking the Graph tab freezes the whole app for 30–50 seconds. The previous tab stays on screen, so the app looks broken. Switching between other tabs is fast.
- Loading takes 30–50 seconds when it should take about one second.
- The graph shows thousands of nodes, which ignores the earlier rule: show only active work and the next few steps.
- There's no way to scroll, pan or zoom, so the result can't be read.

**Likely causes (to confirm).** Blocking work on the main or renderer thread, such as a synchronous CLI call (execSync or similar), or laying out the full graph in the renderer. Fetching the whole task history with no filter at the source.

**Required.**
- **Instant switch.** Clicking Graph switches tabs right away and shows a skeleton or loading state. Data loading and graph layout must never block the UI. Run them asynchronously, with layout in a worker.
- **Filter at the source.** The query returns only in-progress, blocked and to-do tasks, plus about the next three steps of each chain. Done tasks are left out by default. A collapsed "N done" node expands on demand, and a "…" node expands longer chains. Use proper indexes so the query stays well under one second at 100–1000× today's data.
- **Target.** Graph visible within about one second of the click on a typical project. Cached data shows at once and refreshes in the background, like the other tabs.
- **Navigation.** Pan by dragging or trackpad, pinch and scroll to zoom, a fit-to-screen button, and click a node to see its detail.
- **Readable layout.** Lay out the graph by dependency direction and keep edge crossings low. With the filter in place there should only be dozens of nodes, not thousands.
- **Instrumentation.** Time each stage (fetch, transform, layout, render) and log the timings, so any slowness can be traced straight away.

## 5. Coordinator tab: loads nothing

**Problem.** The Coordinator tab used to show a long, noisy list of tasks and jobs that wasn't useful. Now it shows nothing at all. An earlier version complained about running CLI 0.30.5 even though that was the latest version.

**Required.**
- **Fix the breakage first.** Find out why the tab loads no data. Fix the version check so it never rejects the current CLI. If data really is unavailable, say so in one short line with what to do. Never show a blank tab.
- **Show only what's live.** No history. List only the orchestrators active right now, optionally drawn as a graph.
- **Per orchestrator:** who is driving it, how many tasks are active, and a few key numbers (blocked, waiting on review).
- **Overlaps.** Show where orchestrators' tasks overlap or depend on each other, as an advisory warning.
- Same performance rules as the graph: instant switch, a skeleton while loading, about one second to show data.

## Acceptance

- No custom burger button. Halt Fleet is in the native menu.
- Live tab and `fugaro watch` show one flat job list.
- No nested scroll bars or horizontal scrolling anywhere in the console.
- Graph tab switches instantly, shows data in about one second, shows only active and near-future work, and supports pan and zoom.
- Coordinator tab loads within about one second and shows active orchestrators, their drivers, task counts and overlaps.
