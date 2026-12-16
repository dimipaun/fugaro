# Implementation plan: hidden prompt echo

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4350: the one-line prompt draws one `*` per character as input arrives (T1).
- D4354: stars that wrap are erased by cursor moves computed from the terminal's width, never `\b` across a row (T1).
- D4352: Backspace drops one rune, Ctrl-U clears the value (T1; T2 inherits them).
- D4353: `received N characters` stays after Enter (T1).
- D4351: the PEM prompt draws a line count redrawn in place, on the same loop (T2).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply. Hermetic tests only: the pty fixture (`newTTY`, `startRead` in `internal/cli/secrets_pty_test.go`, build tag `darwin || linux`), no network.
- `internal/cli` is opted in to test labels (`docs/test-labels/map.json`): a new test file carries its `//fugaro:labels` line. The engine lives in `secrets_hidden.go` so the `secrets` glob (`internal/cli/secrets*.go`) covers it; its test is labelled `secrets initsecrets`.
- No secret-shaped literal in a test: reuse `tokenValue` / `credsValue` as the existing pty tests do.
- The no-prompt policy is unchanged (F7): the read still fails at once off a terminal, and the lint's sanctioned list names the engine with D1540's reason.
- Comments explain why. Messages stay under about 140 characters.
- Never: echo a byte of the value, write the value to any log, or leave the terminal raw on any exit path (Ctrl-C, ctx cancel, panic, error).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The terminal is restored on every exit: Enter, Ctrl-C (byte 3), ctx cancel, Ctrl-D, the size cap, a panic | T1 (pty tests for each), T2 (the PEM path) |
| No byte of the value reaches the screen; only `*`, and the erase sequences, are written | T1 |
| A star is erased correctly at a wrap (F5) | T1 (the bytes, against a fixed width), Check 1320 (a real screen) |
| Backspace counts runes, not bytes (F4) | T1 (a multi-byte rune test) |
| Output while raw ends lines with `\r\n` or writes none (F3) | T1, T2 |
| Nothing is written after the engine returns; the reading goroutine only reads (F12) | T1 (`-race` on the cancel test) |
| Every buffer holding value bytes is cleared on every exit, bytes after Enter included | T1, T2 |
| No read is outstanding after a hidden read returns, so the next prompt gets its whole value (F12) | T1 (`TestTwoHiddenPromptsInOneProcess`) |
| Only the two hidden prompts call the engine (F13) | T1, T2 |

## Slice 1: feedback as input arrives

### T1: the shared raw-line engine, with stars on the one-line prompt
- Acceptance: `readHiddenLine` reads through a new shared engine (`internal/cli/secrets_hidden.go`) in raw mode. For each rune it draws one `*`. Backspace erases the last rune's star by absolute column (`ESC[<n>G`, `ESC[K`), moving up a row (`ESC[A`) when the star sits on the row above, and never by `\b` (D4354, F5). Ctrl-U erases every star and clears the value. Where a star cannot be reached (the width is unknown, or it scrolled off the top), the erase writes `\r\n`, the prompt and the remaining stars afresh (F5). Enter ends the read: the value excludes the `\r`/`\n`, the line is restored, and `received N characters` follows (D4353). Ctrl-C (byte 3) and ctx cancel restore the terminal and return `errCancelled` with nothing kept; `creds set` and `secrets` exit 1 with `cancelled; nothing was stored`, and a stage fails as it does on SIGINT (F2). Ctrl-D is ignored, as today; a real end of input or hangup ends the read with an error (F11). The reading goroutine only reads chunks and sends them on a channel: decoding, the held value and all drawing happen on the caller's goroutine, nothing is written after the engine returns, and the goroutine reads only when the caller asks for the next chunk, so no read is outstanding after Enter (F12). A test asserts the engine's only caller is `readHiddenLine` (F13). Escape sequences, including bracketed-paste markers, are dropped. The read stops at `maxSecretBytes+3`, with a message that names no store (F10). `noprompt_lint_test.go` sanctions the engine by name in place of `readHiddenLine`, with D1540's reason, and its read-path comment is updated (F7). `readHiddenPEM` is untouched.
- Files: `internal/cli/secrets_hidden.go` (new), `internal/cli/secrets_hidden_test.go` (new), `internal/cli/secrets.go`, `internal/cli/secrets_pty_test.go`, `internal/cli/noprompt_lint_test.go`. The `TestReadSecretHiddenPrompt*` patterns already match the new pty tests.
- Interfaces: produces the engine, a function over `(ctx, *os.File, prompt io.Writer, text string)` that takes a per-change callback drawing the feedback (called on the caller's goroutine), plus the star renderer, a pure function of (terminal width and height, prompt column, stars before and after) to the bytes to write; after a star in the last column it writes `\r\n` (F5). T2 consumes the engine.
- Tests: `TestStarRendererWrap` (pure: stars across a wrap at width 20, a star exactly at the last column followed by `\r\n`, erase back over the row, Ctrl-U from two rows, width 0 and a star above the top falling back to a fresh line), `TestReadSecretHiddenPromptStars` (pty: N stars for N runes, a multi-byte rune is one star and one Backspace; everything after the prompt text is `*` or one of the renderer's sequences, checked as an allow-list, not by searching for the value), `TestReadSecretHiddenPromptCtrlC` (pty: byte 3 cancels, terminal restored, nothing echoed, `creds set` exits 1 with `cancelled; nothing was stored`), `TestHiddenEngineCallers` (the engine's callers), `TestTwoHiddenPromptsInOneProcess` (pty: two hidden reads in sequence, the second gets its whole value), `TestReadSecretHiddenPromptLongLine` (pty: a 5,000-byte line ends at Enter, F9), `TestReadSecretHiddenPromptEnds` (pty: Ctrl-D ignored, a hangup ends the read with an error, the size cap's message names no store, a panic in the decode restores the terminal), plus the existing `TestReadSecretHiddenPrompt`, `TestReadSecretHiddenPromptCancelled`, `TestReadSecretHiddenPromptRefusesMultiline`, `TestCredsSetPromptIsNeverDrawnOver` (unchanged), the other pty tests that read through the one-line prompt (`TestCredsSetReadsHiddenPrompt`, `TestKeyValueAtTheHiddenPromptIsNotEchoed`, `TestAccountsAddClaude*`, `TestSecretNeverInErrors`, `TestJSONNeverPrompts*`, `TestUpdateAsksValuesOnlyUnderAsk`, `TestInitSecretsNeverReadsStdinForProjectCoveredName` and `TestSecretsStageNeverPromptsForARepositoryLevelSecret` (their comments, which say a regression fails rather than hangs, are updated: bytes after Enter are now dropped), `TestInitPromptStatesTheReachOfAProjectWorkflowSecret`, `TestNoCoreDumpsWhileHolding`, `TestFlagsNeverPrompt`, `TestAgentEnvNeverPrompts`, `TestRedirectedOutputNeverPrompts`) and the no-prompt lint (`TestLint*`, `TestNoDecisionReadOutsideTheTwoHelpers`).
- Command: `go test -race ./internal/cli/ -run 'TestStarRenderer|TestHiddenEngine|TestReadSecretHiddenPrompt|TestCredsSet|TestKeyValueAtTheHiddenPrompt|TestAccountsAddClaude|TestSecret|TestJSONNeverPrompts|TestUpdateAsksValues|TestInitSecretsNeverReads|TestInitPromptStates|TestNoCoreDumps|TestFlagsNeverPrompt|TestAgentEnvNeverPrompts|TestRedirectedOutputNeverPrompts|TestTwoHiddenPrompts|TestLint|TestNoDecisionRead' -count=1`
- Red step: `TestReadSecretHiddenPromptStars` fails first: today the screen shows no `*` before Enter.
- Depends on: none.
- Commit: `secrets prompt: draw a * per character as input arrives (#5500)`
- Reviewer tier: opus, with an independent review. It replaces the hidden read of every secret value, and `noprompt_lint_test.go`'s sanctioned list.

### T2: the PEM prompt on the shared engine, with a line count
- Acceptance: `readHiddenPEM` reads through T1's engine instead of its own loop, and keeps every rule it has today: the `-----BEGIN` first line, the end at the `-----END` line, `maxPEMLines`, Ctrl-D's message, and the 64 KiB cap. As lines arrive it shows `N lines` after the prompt, redrawn in place by absolute column as T1's stars are, so a count that wraps is still erased (D4351, F6). T2 extends T1's engine with the per-line hook it needs (the BEGIN and END rules, `maxPEMLines`, Enter continuing the read), which it may: it owns `secrets_hidden.go` at level 2. Backspace and Ctrl-U work within the current line, as D4352 says. `noprompt_lint_test.go` drops the `readHiddenPEM` entry, because the engine's entry covers it, and rewrites its comment that calls `readHiddenPEM` the fourth read. `TestHiddenEngineCallers` adds `readHiddenPEM`.
- Files: `internal/cli/initsecrets.go`, `internal/cli/secrets_hidden.go`, `internal/cli/secrets_hidden_test.go`, `internal/cli/initsecrets_pty_test.go`, `internal/cli/noprompt_lint_test.go`.
- Interfaces: consumes T1's engine and callback, and adds the per-line hook.
- Tests: `TestLineCountRenderer` (pure: 9 → 10 lines erases and redraws only the count), `TestReadHiddenPEMShowsLineCount` (pty: a 28-line dummy PEM shows `28 lines` and no line of it), the existing `TestMultilinePEMAccepted`, `TestPEMPasteRefusedOrCancelled` and `TestSecretPromptHidden` (pty: the BEGIN and END rules, `maxPEMLines`, Ctrl-D, Ctrl-C; the terminal restored each time), extended where a rule has no case yet.
- Command: `go test -race ./internal/cli/ -run 'TestLineCountRenderer|TestReadHiddenPEM|TestMultilinePEM|TestPEMPaste|TestSecretPromptHidden|TestSecretsStage|TestStarRenderer|TestHiddenEngine|TestReadSecretHiddenPrompt|TestCredsSet|TestKeyValueAtTheHiddenPrompt|TestAccountsAddClaude|TestSecret|TestJSONNeverPrompts|TestUpdateAsksValues|TestInitSecretsNeverReads|TestInitPromptStates|TestNoCoreDumps|TestFlagsNeverPrompt|TestAgentEnvNeverPrompts|TestRedirectedOutputNeverPrompts|TestTwoHiddenPrompts|TestLint|TestNoDecisionRead' -count=1` (T1's one-line tests too: T2 changes the shared engine)
- Red step: `TestReadHiddenPEMShowsLineCount` fails first: today the PEM prompt shows nothing.
- Depends on: T1. Its behaviour, not only its interface: T2's pty tests read through the real engine, and a stub of it would not read at all.
- Commit: `secrets prompt: count the PEM's lines as they arrive (#5500)`
- Reviewer tier: opus, with an independent review (the App key's read).

### T3: Check 1320, the prompts on real terminals
- Acceptance: `docs/gcp-live-checklist.md` gains Check 1320, marked owner-run and not run. On a **sandbox installation, never `belong`**, in Terminal.app, iTerm2 and one Linux terminal, the owner:
  0. Runs the check's guard first: one line that refuses a coding agent's session (`CLAUDECODE` set) and a project named `belong`, as Checks 1200 and 1210 do.
  1. Runs `fugaro secrets user set check1320-dummy` and pastes a 150-character dummy (not a credential), in a window narrow enough that the stars wrap at least twice.
  2. Checks that the stars wrap, that Backspace across the wrap leaves no stray star, that Ctrl-U clears every row, and that a double paste shows twice the stars.
  3. Presses Ctrl-U, pastes the dummy once and presses Enter, then checks that `received 150 characters` follows and the scrollback holds no value.
  4. Presses Ctrl-C at a fresh prompt, then checks that the terminal echoes again and nothing was stored.
  5. On a **throwaway installation that has no App key yet**, runs `fugaro update --ask`, pastes a dummy PEM without its `-----END` line at the App key's prompt, checks that the line count rises with the paste, then presses Ctrl-C: nothing is stored. (`secrets set github-app-key` is refused before any read, and `creds set github-app-key` refuses a terminal; the stage is the only way to this prompt.)
  6. Runs `fugaro secrets user rm check1320-dummy`.
  7. Resizes the window while the prompt is open, and records what the stars do (an accepted limit, F5).
  T3 also adds one clause to checklist step 16, Check 600c and Check 631, where they say "nothing echoed": stars or a line count are expected, and only the value's own characters fail (A2).
- Files: `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1` (the checklist's pinned counts).
- Command: as Tests.
- Red step: none (docs only).
- Depends on: none. It is written from the reconciliation; the owner runs it after T1 and T2 are released.
- Commit: `docs(gcp-live-checklist): Check 1320, hidden prompt feedback on real terminals (#5500)`
- Reviewer tier: standard.
- Owner-run: Check 1320 itself. Its steps are not a script, because what it checks is what a screen draws, which only a person sees; its guard (step 0) is the one scriptable part. No agent runs any step of it.

## Parallel execution

| Level | Tasks |
| --- | --- |
| 1 | T1, T3 |
| 2 | T2 |

Critical path: T1 → T2.

The edges broken and kept:
- **T1 → T2, kept.** T2 needs the engine's behaviour, not just its interface, because its pty tests read through it. The contract that would break this edge is the engine, which is most of T1, so the break would gain nothing.
- T3 has no edge. Its text comes from the reconciliation, not from code.

`fugaro plan graph` reads no broken edge and no gain: the path is T1 → T2 before and after. The decoupling pass is on for `dimipaun/fugaro` (`planning.decoupling` true, rigor `pro`). It ran, and no edge could be broken.

Shared files, by level:

| File | Level 1 | Level 2 |
| --- | --- | --- |
| `internal/cli/secrets_hidden.go` | T1 | T2 |
| `internal/cli/secrets_hidden_test.go` | T1 | T2 |
| `internal/cli/noprompt_lint_test.go` | T1 | T2 |
| `internal/cli/secrets.go` | T1 | |
| `internal/cli/secrets_pty_test.go` | T1 | |
| `internal/cli/initsecrets.go` | | T2 |
| `internal/cli/initsecrets_pty_test.go` | | T2 |
| `docs/gcp-live-checklist.md` | T3 | |

No level has two writers of one file.

Contract changes anticipated: none outside the plan. T2 extending the engine with its per-line hook is planned work, not a contract change, because no contract task exists and T2 owns the file at level 2.

## Checks the plan takes

Check 1320 (T3): the star wrap and erase, Ctrl-U, Ctrl-C and the PEM line count, on Terminal.app, iTerm2 and one Linux terminal. Owner-run, on a sandbox. It settles U1.

## After-deploy steps

None. The change is local to the CLI binary, and `fugaro update` has nothing to migrate. The release notes' `### For operators` stays "run `fugaro update`".

## Considered and declined

- A running count on the one-line prompt (D4350's recommendation): the owner chose stars.
- Stars on the PEM prompt: about 1,700 of them would fill the screen (D4351 follow-up).
- Ctrl-W word erase (D4352): rarely useful over a hidden token.
- A second, separate raw reader beside `readHiddenPEM`'s: F1. One loop serves both prompts.
