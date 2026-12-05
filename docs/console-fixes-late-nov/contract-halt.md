# The fleet halt's contract (C-HALT)

**Status: written with the plan's task C-HALT. The names, the argv, the outcome shape and the factory below are
frozen; everything else in the plan is still unapproved.**

This document is the contract [implementation-plan.md](implementation-plan.md) asks C-HALT for, and it is what the
tasks that follow read instead of each other's code. The types and the argv live in
[`console/src/shared/halt.ts`](../../console/src/shared/halt.ts), the factory is
[`console/src/main/halt.ts`](../../console/src/main/halt.ts) behind the entry seam
[`console/src/main/halt-entry.ts`](../../console/src/main/halt-entry.ts), and
[`console/test/unit/halt-contract.test.ts`](../../console/test/unit/halt-contract.test.ts) holds the two to each
other. The decisions behind it are **D3530** (the menu's halt action really halts, through a new IPC operation driven
from the main-process confirm window) and **D3532** (what the dialog counts and says), and the findings it answers are
**F1** (the button does nothing), **F2** (where the count comes from) and **F32** (what making a kill reachable
touches).

Three tasks are written against it and import nothing from each other: **RH** adds `fleet.halt` to the allow-list
`CONSOLE_OPERATIONS` with its spawn rows and its §5.1 table row, **HM1** draws the header's More menu whose only item
calls the bridge member, and **HM2** writes the real factory behind that member. **I-HALT** re-exports HM2's factory
in place of the stub's, wires the confirm window's halt phase, and deletes the stub.

## The operation and the member

| | |
| --- | --- |
| IPC operation | `fleet.halt` (`FLEET_HALT_OPERATION`) |
| preload member | `haltFleet(): Promise<HaltOutcome>` (`FLEET_HALT_METHOD`) |
| argument | **none** |
| reduced view | `kill` (`REDUCED_VIEW_OPERATIONS`) |

The operation takes no argument, so there is no payload to validate and no project for a renderer to name: the project
the halt lands in is **main's own read** of the active installation (`HaltDeps.project`, design section 3.4 rule 3),
exactly as the launch's and the settings editor's are. The renderer calls the member and reads the outcome; it cannot
name a scope, a reason or a repository.

## The outcome

```ts
type HaltOutcomeKind = 'halted' | 'cancelled' | 'refused' | 'busy'

interface HaltOutcome {
  kind: HaltOutcomeKind
  count: number | null   // the number the dialog showed, or null when none was read
  error: string | null   // the one line a refusal is refused with; null on the other three
}
```

- **`halted`** — the kill switch is set. `count` is the number the dialog stated.
- **`cancelled`** — Cancel, or the window closed. Nothing was spawned. `count` is what the dialog stated, or `null`.
- **`refused`** — the halt did not happen: the reduced mode refused the operation (RH), or the kill the CLI was asked
  for did not succeed. `error` is **one line** — the CLI's own sentence where it is the CLI's, the console's own
  where it is the console's — and it is what the menu shows. `count` is what the dialog stated, or `null`.
- **`busy`** — a second `haltFleet` call arrived while a dialog was already open. No second window opens, nothing is
  spawned, and `count` is `null`.

One shape rather than a union, because the menu's one line reads the same two facts (how many, and why not) off any
kind. `HALT_OUTCOME_KINDS` is the closed four; a later task may not widen it by spelling a fifth.

## The factory and its dependencies

```ts
interface HaltDeps {
  spawn: HaltSpawner            // (argv: readonly string[]) => Promise<HaltRun>
  openConfirm: HaltConfirmer    // (question: {project, count}) => Promise<boolean>
  project: string               // the active installation, main's own read
}

function createHaltFleet(deps: HaltDeps): () => Promise<HaltOutcome>
```

The factory is the whole of the wiring: the handler in `console/src/main/index.ts` stays `createHaltFleet(deps)`
whether `spawn` and `openConfirm` are the stub's or the real ones, so **I-HALT changes no operation and no row of the
allow-list** — it swaps the re-export in `console/src/main/halt-entry.ts` for HM2's factory and passes the confirm
window's halt phase, the CLI's own spawner and the active installation's project into the deps. `HaltSpawner` takes the argv as words, so the seam carries no plan and no flag a caller could add; `HaltConfirmer`
carries the question the window is shown and answers whether **Halt** was chosen (`false` is Cancel, the window closed
and every other way of not choosing).

## The argv

The halt adds **exactly one** argv to the allow-list. Both are in `console/src/shared/halt.ts`.

| What | argv | Allow-list |
| --- | --- | --- |
| the count | `budget show --all --json` | already granted: `budget.show`'s own row with its `all` argument |
| the halt | `budget kill --all --reason "halted from the console"` | the one new argv (RH) |

**The count comes from `budget show --all --json`, and `--all` is load-bearing.** Without it the read covers only the
project config's repositories, while `budget kill --all` halts every repository the database knows, so the number the
dialog stated would undercount (F2). The document's **top-level `running` array** is the whole list, however many
repositories it names; the count is its length, read when the dialog opens and stated as of then. A read that fails is
not a refusal: the dialog says the count is unknown and still offers Halt (D3532).

**The reason is one argv word, never shell text.** Nothing the console runs goes through a shell, so `--reason` is
handed `halted from the console` as a single argument, with no quotes of its own — a word that carried quotes would
reach the CLI with them in it. It is `HALT_REASON`, the last word of `HALT_KILL_ARGV`.

## What stays out of reach

The halt is the **only** kill in reach of the console, and the contract is a rule about the other three as much as
about this one (D3530):

- **`budget resume` stays on `NEVER_REACHABLE`.** Clearing the switch is not the console's to do; RH leaves its row
  untouched, and the menu's one line names the command an operator runs instead.
- **`budget kill --repo` and `budget kill --workspace` stay unreachable.** RH gives `NEVER_REACHABLE`'s `budget kill`
  row an `except: ['fleet.halt']` and adds flag rows that keep `--repo` and `--workspace` out of reach, so the only
  kill the surface admits is `--all`.
- **The halt is hidden and refused in the reduced mode, like every kill control.** HM1 withholds the menu item where
  `hidesView('kill')` holds, and `fleet.halt` is in `REDUCED_VIEW_OPERATIONS.kill` (RH), so a dialog never opens there
  and the factory's `refused` path is not the reduced mode's gate — the gate is the surface's, before the dialog
  (`.claude/rules/console.md`). Whether the halt answers during a licence **lapse** was open (O5), and the code settled it: it answers (`docs/console-fixes-dec/` F9). It spends nothing,
  but the lapse refuses writes.

The dialog asks for **no typed text** (D3531, F5): one click on Halt, or Cancel.

## The stub, and its deletion

C-HALT's `console/src/main/halt-stub.ts` exported `createHaltFleet` with the contract's signature and no behaviour: it
answered `{kind: 'cancelled', count: null, error: null}` and read none of its deps — it spawned no child and opened no
window. It existed so RH and HM1 could be built and reviewed against a registered handler that cannot spend, and
**I-HALT deleted it**: the seam `console/src/main/halt-entry.ts` re-exports the real factory in its place, and
`main/index.ts` builds that factory over the confirm window's halt phase and the CLI's own spawner.

## The one edit outside C-HALT's own files

`console/test/unit/screen-literals.test.ts` holds the list of the shared modules it scans as an exact set, on purpose:
"a module added to the renderer is a deliberate edit here". `shared/halt.ts` is named in that list, and that is the
whole of the change to that file. C-HALT adds no dependency, no build step and no fixture directory.
