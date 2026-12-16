# Implementation plan: hidden prompt echo

Builds `spec.md` as amended by `reconciliation.md`.

**Status: nothing is implemented, and no task is approved.** Each task needs the owner's explicit go. Answers that shaped the plan:
- D4340: the one-line prompt draws one `*` per character as input arrives (T1).
- D4344: stars that wrap are erased by cursor moves computed from the terminal's width, never `\b` across a row (T1).
- D4342: Backspace drops one rune, Ctrl-U clears the value (T1; T2 inherits them).
- D4343: `received N characters` stays after Enter (T1).
- D4341: the PEM prompt draws a line count redrawn in place, on the same loop (T2).

## Conventions

- `CLAUDE.md` and `.claude/rules/tests.md` apply. Hermetic tests only: the pty fixture (`newTTY`, `startRead` in `internal/cli/secrets_pty_test.go`, build tag `darwin || linux`), no network.
- `internal/cli` is opted in to test labels (`docs/test-labels/map.json`): a new test file carries its `//fugaro:labels` line.
- No secret-shaped literal in a test: reuse `tokenValue` / `credsValue` as the existing pty tests do.
- The no-prompt policy is unchanged (F7): the read still fails at once off a terminal, and the lint's sanctioned list names the engine with D1540's reason.
- Comments explain why. Messages stay under about 140 characters.
- Never: echo a byte of the value, write the value to any log, or leave the terminal raw on any exit path (Ctrl-C, ctx cancel, panic, error).

## Global constraints and review focus

| Constraint | Pinned by |
| --- | --- |
| The terminal is restored on every exit: Enter, Ctrl-C (byte 3), ctx cancel, Ctrl-D, the size cap, a panic | T1 (pty tests for each), T2 (the PEM path) |
| No byte of the value reaches the screen; only `*`, and the erase sequences, are written | T1 |
| A star is erased correctly at a wrap (F5) | T1 (the bytes, against a fixed width), Check 1310 (a real screen) |
| Backspace counts runes, not bytes (F4) | T1 (a multi-byte rune test) |
| Output while raw ends lines with `\r\n` or writes none (F3) | T1, T2 |

## Slice 1: feedback as input arrives

### T1: the shared raw-line engine, with stars on the one-line prompt
- Acceptance: `readHiddenLine` reads through a new shared engine (`internal/cli/hiddenread.go`) in raw mode. For each rune it draws one `*`. Backspace erases the last rune's star, using cursor moves when the star sits on the row above (D4344). Ctrl-U erases every star and clears the value. Enter ends the read: the value excludes the `\r`/`\n`, the line is restored, and `received N characters` follows (D4343). Ctrl-C (byte 3) and ctx cancel restore the terminal and return `errCancelled` with nothing kept. Ctrl-D on an empty value returns the end-of-input error of today (F11). Escape sequences, including bracketed-paste markers, are dropped. The read stops at `maxSecretBytes+3` (F10). `noprompt_lint_test.go` sanctions the engine by name in place of `readHiddenLine`, with D1540's reason, and its read-path comment is updated (F7). `readHiddenPEM` is untouched.
- Files: `internal/cli/hiddenread.go` (new), `internal/cli/hiddenread_test.go` (new), `internal/cli/secrets.go`, `internal/cli/secrets_pty_test.go`, `internal/cli/noprompt_lint_test.go`.
- Interfaces: produces the engine, a function over `(ctx, *os.File, prompt io.Writer, text string)` that takes a per-change callback drawing the feedback, plus the star renderer, a pure function of (terminal width, prompt column, stars before and after) to the bytes to write. T2 consumes the engine.
- Tests: `TestStarRendererWrap` (pure: stars across a wrap at width 20, erase back over the row, Ctrl-U from two rows), `TestReadSecretHiddenPromptStars` (pty: N stars for N runes, a multi-byte rune is one star and one Backspace), `TestReadSecretHiddenPromptCtrlC` (pty: byte 3 cancels, terminal restored, nothing echoed), plus the existing `TestReadSecretHiddenPrompt`, `TestReadSecretHiddenPromptCancelled`, `TestReadSecretHiddenPromptRefusesMultiline`, `TestCredsSetPromptIsNeverDrawnOver` and the no-prompt lint (`TestLint*`, `TestNoDecisionReadOutsideTheTwoHelpers`).
- Command: `go test ./internal/cli/ -run 'TestStarRenderer|TestReadSecretHiddenPrompt|TestCredsSetPromptIsNeverDrawnOver|TestLint|TestNoDecisionRead' -count=1`
- Red step: `TestReadSecretHiddenPromptStars` fails first: today the screen shows no `*` before Enter.
- Depends on: none.
- Commit: `secrets prompt: draw a * per character as input arrives (#5500)`
- Reviewer tier: opus, with an independent review. It replaces the hidden read of every secret value, and `noprompt_lint_test.go`'s sanctioned list.

### T2: the PEM prompt on the shared engine, with a line count
- Acceptance: `readHiddenPEM` reads through T1's engine instead of its own loop, and keeps every rule it has today: the `-----BEGIN` first line, the end at the `-----END` line, `maxPEMLines`, Ctrl-D's message, and the 64 KiB cap. As lines arrive it shows `N lines` after the prompt, redrawn in place by erasing only the count's width, never wrapping (D4341, F6). Backspace and Ctrl-U work within the current line, as D4342 says. `noprompt_lint_test.go` drops the `readHiddenPEM` entry, because the engine's entry covers it.
- Files: `internal/cli/initsecrets.go`, `internal/cli/hiddenread.go`, `internal/cli/hiddenread_test.go`, `internal/cli/initsecrets_pty_test.go`, `internal/cli/noprompt_lint_test.go`.
- Interfaces: consumes T1's engine and callback.
- Tests: `TestLineCountRenderer` (pure: 9 → 10 lines erases and redraws only the count), `TestReadHiddenPEMShowsLineCount` (pty: a 28-line dummy PEM shows `28 lines` and no line of it), the existing `TestMultilinePEMAccepted`, `TestPEMPasteRefusedOrCancelled` and `TestSecretPromptHidden` (pty: the BEGIN and END rules, `maxPEMLines`, Ctrl-D, Ctrl-C; the terminal restored each time), extended where a rule has no case yet.
- Command: `go test ./internal/cli/ -run 'TestLineCountRenderer|TestReadHiddenPEM|TestMultilinePEM|TestPEMPaste|TestSecretPromptHidden|TestLint|TestNoDecisionRead|TestInitSecrets' -count=1`
- Red step: `TestReadHiddenPEMShowsLineCount` fails first: today the PEM prompt shows nothing.
- Depends on: T1. Its behaviour, not only its interface: T2's pty tests read through the real engine, and a stub of it would not read at all.
- Commit: `secrets prompt: count the PEM's lines as they arrive (#5500)`
- Reviewer tier: opus, with an independent review (the App key's read).

### T3: Check 1310, the prompts on real terminals
- Acceptance: `docs/gcp-live-checklist.md` gains Check 1310, marked owner-run and not run. On a **sandbox installation, never `belong`**, in Terminal.app, iTerm2 and one Linux terminal, the owner:
  1. Runs `fugaro secrets set` on a dummy name and pastes a 150-character dummy (not a credential).
  2. Checks that the stars wrap, that Backspace across the wrap leaves no stray star, that Ctrl-U clears every row, and that a double paste shows twice the stars.
  3. Presses Enter, then checks that `received 150 characters` follows and the scrollback holds no value.
  4. Presses Ctrl-C at a fresh prompt, then checks that the terminal echoes again and nothing was stored.
  5. Pastes a dummy PEM through `fugaro update`'s secrets stage, or `secrets set github-app-key` on the sandbox, and checks that the line count rises with the paste.
  6. Deletes the dummy secret.
  It also records U2: whether a paste over 1024 bytes was cut on macOS before this change.
- Files: `docs/gcp-live-checklist.md`.
- Tests: `go test ./internal/cli/ -run Docs -count=1` (the checklist's pinned counts).
- Command: as Tests.
- Red step: none (docs only).
- Depends on: none. It is written from the reconciliation; the owner runs it after T1 and T2 are released.
- Commit: `docs(gcp-live-checklist): Check 1310, hidden prompt feedback on real terminals (#5500)`
- Reviewer tier: standard.
- Owner-run: Check 1310 itself. No agent runs any step of it.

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
| `internal/cli/hiddenread.go` | T1 | T2 |
| `internal/cli/hiddenread_test.go` | T1 | T2 |
| `internal/cli/noprompt_lint_test.go` | T1 | T2 |
| `internal/cli/secrets.go` | T1 | |
| `internal/cli/secrets_pty_test.go` | T1 | |
| `internal/cli/initsecrets.go` | | T2 |
| `internal/cli/initsecrets_pty_test.go` | | T2 |
| `docs/gcp-live-checklist.md` | T3 | |

No level has two writers of one file.

Contract changes anticipated: none.

## Checks the plan takes

Check 1310 (T3): the star wrap and erase, Ctrl-U, Ctrl-C and the PEM line count, on Terminal.app, iTerm2 and one Linux terminal. Owner-run, on a sandbox. It settles U1 and U2.

## After-deploy steps

None. The change is local to the CLI binary, and `fugaro update` has nothing to migrate. The release notes' `### For operators` stays "run `fugaro update`".

## Considered and declined

- A running count on the one-line prompt (D4340's recommendation): the owner chose stars.
- Stars on the PEM prompt: about 1,700 of them would fill the screen (D4341 follow-up).
- Ctrl-W word erase (D4342): rarely useful over a hidden token.
- A second, separate raw reader beside `readHiddenPEM`'s: F1. One loop serves both prompts.
