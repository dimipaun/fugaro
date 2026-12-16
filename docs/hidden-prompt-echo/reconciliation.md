# Hidden prompt echo: reconciliation

Checked against `main` at 0d4d58694e on 2026-12-16. Where this document and [spec.md](spec.md) disagree, this one wins.

## Assumptions

A1. "The hidden prompt" means every read that goes through `readHiddenLine` (`internal/cli/secrets.go`): `fugaro secrets set` / `creds set` at a terminal, the `secrets` stage of `setup`/`update`, and every `valueSpec{secret: true}` read through `readValueIn` (`internal/cli/valueentry.go`). One change covers them all.
A2. A marker is not an echo of the value. "Nothing echoed" in the owner checks (`docs/gcp-live-checklist.md` step 16, Check 600c) means no byte of the value reaches the screen; a `*` per character, or a count, reveals only the length, which `received N characters` (#5186) already prints.
A3. The prompt starts at column 1: `stepRun.ask` takes the in-flight line down with `\r\x1b[K` before the prompt is written (`report_prompt_pty_test.go` pins it).
A4. The CLI ships for darwin and linux only (`.goreleaser.yaml` `goos: [darwin, linux]`), so raw mode is `golang.org/x/term`'s on a unix tty. No Windows console path is needed.

## Spec concept, what the repository already has

| Spec concept | Already in the repository |
| --- | --- |
| "a raw-mode reader of its own" | `readHiddenPEM` (`internal/cli/initsecrets.go`): `term.MakeRaw`, a byte loop that drops escape sequences (CSI, SS3, the bracketed-paste markers), Backspace, Ctrl-C to `errCancelled`, Ctrl-D, the 64 KiB cap, a panic that restores the terminal, and a goroutine for ctx cancel |
| "count runes, not bytes" | `readHiddenLine` prints `received %d characters` from `utf8.RuneCount` |
| "restore the terminal and store nothing on Ctrl-C" | `readHiddenLine` restores the saved state on `ctx.Done()`; `errCancelled` says "cancelled; nothing was stored" |
| a pty to test it | `github.com/creack/pty` (tests only), `newTTY`/`startRead` in `internal/cli/secrets_pty_test.go` |

## Findings

**F1 (Exists).** The raw reader the issue asks for exists as `readHiddenPEM`'s loop. The new one-line reader takes that loop out into one shared function both prompts call, rather than writing a second. *Design:* one engine, two callers; the PEM prompt changes too (D4351).

**F2 (Wrong).** The issue implies `term.ReadPassword` reads raw. It doesn't: on unix it turns ECHO off and leaves ICANON and ISIG on, so today the kernel does the line editing (Backspace, Ctrl-U, Ctrl-W) and turns Ctrl-C into SIGINT, which cancels ctx through main's `signalContext`. In raw mode none of that happens. The reader has to handle Ctrl-C itself (byte 3, as `readHiddenPEM` does), and line editing is now its job (D4352). Ctrl-Z and Ctrl-\ become inert, which is fine for a paste prompt. *Design:* the ctx path stays for SIGTERM. `TestReadSecretHiddenPromptCancelled` still cancels through ctx and needs a sibling test that sends byte 3. Byte 3 returns `errCancelled` without cancelling ctx (`cmd/fugaro/main.go`'s `signalContext`). `creds set` and the `secrets` commands exit 1 with `cancelled; nothing was stored`, as SIGINT gave them. In a `setup`/`update` stage it fails that stage, as SIGINT did and as byte 3 at the PEM prompt does today (`TestPEMPasteRefusedOrCancelled`). Unlike SIGINT, the stages behind `secrets` settle as blocked ("waits for secrets") rather than cancelled, and a machine-local stage behind it (`plugin`) still runs: an accepted difference the PEM prompt already has (amended after review, rounds 2 and 3).

**F3 (Gap).** Raw mode also turns OPOST off, so `\n` written while raw does not return the cursor to column 1. The engine writes its markers while raw and its closing newline only after `term.Restore`, as `readHiddenPEM`'s `finish` does.

**F4 (Gap).** Backspace in `readHiddenPEM` drops one byte. Under "count runes" (spec) it has to drop the whole last UTF-8 rune and erase one marker. Ctrl-U (D4352) drops everything and erases every marker.

**F5 (Gap).** With one `*` per character (D4350), a token longer than the room after the prompt wraps (an OAuth token is 100+ characters; the prompt itself is 73 characters with `claude-oauth-token`). `\b \b` does not move back over a wrapped row, and terminals defer the wrap at the last column ("pending wrap"), so the cursor's position after a star at the last column depends on the terminal. The answer (D4354) tracks the column from `term.GetSize` and always erases by absolute moves (`ESC[A`, `ESC[<n>G`, `ESC[K`), never by `\b`: after a star at the last column many terminals move `\b` to the column before it, so even within one row `\b \b` erases the wrong star (amended after review, round 1). After a star lands in the last column the renderer writes `\r\n`, as linenoise does, so the cursor's row is known on every terminal; the renderer takes the terminal's height as well as its width, to know when a star has scrolled off the top (amended after review, round 2). `ESC[A` stops at the top of the screen: where a star cannot be reached (a value whose stars scrolled off the top, `term.GetSize` failing or answering 0, a dumb terminal), the erase writes `\r\n`, the prompt and the remaining stars afresh. A resize while the prompt is open is an accepted limit that Check 1320 records. A pty has no screen, so the CI tests check the bytes written. Whether a real terminal draws them right is Check 1320 (U1).

**F6 (Gap).** The PEM prompt's feedback (D4351) is a line count: about 1,700 stars would fill the screen (D4351 follow-up). It is redrawn in place by the same absolute moves as the stars, because the PEM prompt is 122 characters with `github-app-key` and the count can wrap at some widths (amended after review, round 1).

**F7 (Rule).** `internal/cli/noprompt_lint_test.go` flags every one-argument `.Read` call and `term.ReadPassword`, except in the sanctioned functions it lists by name (`secrets.go:readHiddenLine`, `initsecrets.go:readHiddenPEM`). Moving the loop into a shared function moves the `f.Read` into a function the list doesn't name, and the lint fails. *Design:* the shared engine's name replaces both entries, with the reason D1540 gives (value entry is how a value is entered, not a confirmation). The lint's own comment, which describes the read path readValue → readHidden → readHiddenLine, is updated in the same task. The no-prompt policy is unchanged: this is the same terminal read, and it still fails at once off a terminal.

**F8 (Rule).** `TestCredsSetPromptIsNeverDrawnOver` (`report_prompt_pty_test.go`) pins `received N characters` after Enter. D4353 keeps that line, so the test stays unchanged; the stars are checked by T1's own pty tests.

**F9 (Gap).** Today the macOS tty driver's canonical-mode line limit applies to a hidden paste (MAX_CANON, 1024 bytes on darwin). A probe in review (round 2) found a 1,500-byte line never completes `term.ReadPassword` on darwin: the overflow and its newline are dropped and the read hangs. Raw mode removes the limit, so a long value pasted at the one-line prompt now ends at Enter.

**F10 (Gap).** `readHiddenLine` has no size cap today; the callers' `validateSecret` refuses over 64 KiB after the read. The shared engine stops at `maxSecretBytes+3` as `readHiddenPEM` does, which bounds the stars too. Callers keep their own limits (`creds set` checks `validateBundleValue`'s 8 KiB), so the engine's over-cap message names no store.

**F11 (Gap).** Today Ctrl-D is ignored at the one-line prompt: in canonical mode it makes the read return `(0, nil)`, which `term.ReadPassword`'s loop reads past (corrected after review, round 2). The engine ignores the Ctrl-D byte too; Enter is the only way to submit. A real end of input or hangup (`Read` returning `io.EOF`) still ends the read with an error and never spins. `readHiddenPEM` keeps its own Ctrl-D rule (T2). Bytes that arrive after Enter in the same read are dropped and cleared.

**F12 (Gap, found in review).** `readHiddenPEM`'s loop works on its reading goroutine, which a cancel abandons. If the feedback were drawn there, the abandoned goroutine would keep drawing after the engine returned, over "cancelled; nothing was stored", and would race the caller's writes to `prompt` (CI runs `-race`). *Design:* the goroutine only reads chunks and sends them on a channel. Decoding, the held value and all drawing happen on the caller's goroutine, and nothing is written after the engine returns. The goroutine reads only when the caller asks for the next chunk, so no read is outstanding after Enter, the cap or an error; only a ctx cancel leaves one, as today. A free-running reader would take the start of the next prompt's paste: the `secrets` stage asks several names in one process, and a truncated value can still pass `validateSecret` (amended after review, round 2).

**F13 (Rule, found in review).** The no-prompt lint sanctions read sites by function name, not by caller. A generic raw-read engine could later back a y/N prompt that the lint would not see. *Design:* a test asserts that the engine's only callers are `readHiddenLine` and `readHiddenPEM`.

## Decisions

| # | Question | Recommendation | Answer |
| --- | --- | --- | --- |
| D4350 | What the one-line hidden prompt shows as input arrives | A running count redrawn in place: fixed width, never wraps | **One `*` per character** (2026-12-16; not the recommendation): a double paste shows as twice the stars. D4354 follows from it |
| D4351 | The PEM prompt (`readHiddenPEM`) shows feedback too | Yes, the same count, from the shared loop | **Yes** (2026-12-16). Follow-up after D4350: it shows a **line count** (`12 lines`) redrawn in place, not stars (2026-12-16, recommended) |
| D4352 | Line-editing keys in raw mode | Backspace drops one rune, Ctrl-U clears the value; Ctrl-W and arrows ignored | **Backspace + Ctrl-U** (2026-12-16) |
| D4353 | Keep `received N characters` after Enter | Keep: the final count stays in the scrollback | **Keep** (2026-12-16) |
| D4354 | Stars that wrap past the terminal width | Track the column from the terminal width; erase across a wrap with cursor moves | **Redraw with cursor-up** (2026-12-16) |

The issue's other points are settled with no decision: Ctrl-C restores the terminal and stores nothing (F2); Enter ends the read, and today's trailing-newline rule is kept, because the reader never puts the `\r` or `\n` into the value; runes are counted (F4); and a bracketed paste arrives in one read, so its stars appear all at once.

The comments: paulkore's point, that the prompt should reassure the user *before* Enter, is the objective D4350 serves. The work comes to one shared loop plus a star renderer, because `readHiddenPEM` already does most of it (F1).

## Open tensions and items

None. D4350 (stars) and D4351 ("the same count") pulled against each other, and the D4351 follow-up settled it: stars on the one-line prompt, a line count on the PEM prompt.

## UNVERIFIED

**U1.** Whether Terminal.app, iTerm2 and a Linux terminal draw the wrap-aware star erase correctly, given their pending-wrap behaviour differs. A pty only sees the bytes. Settled by Check 1320, which the owner runs.

**U2.** Settled in review (round 2): see F9.
