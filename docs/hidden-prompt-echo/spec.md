# Hidden prompt echo

Owner: Dimi Paun. Written 2026-12-16 from the owner's words: "create spec for issue 5500", the issue below, as filed, unchanged, with its two comments.

## Issue #5500: Hidden secret prompt: show input as it arrives, not only 'received N characters' after Enter

Follow-up to #5186. 0.41.0 prints `received 25 characters` after Enter. That's helpful, but it comes too late to answer the question #5186 asked: while the prompt is open, did the typing or paste land, and did it land once? Until Enter, the prompt still shows nothing.

`readHiddenLine` (`internal/cli/secrets.go`) uses `term.ReadPassword`, which returns only at Enter, so no feedback is possible before then.

**Expected:** feedback as input arrives, before Enter. For example:
- one `*` per character, which also makes a double paste visible; or
- a running count on the prompt line (`37 characters`), redrawn in place.

This needs a raw-mode reader of its own instead of `term.ReadPassword`. It should:
- erase a marker on Backspace;
- restore the terminal and store nothing on Ctrl-C, as now;
- end at Enter, keeping the trailing-newline rule;
- count runes, not bytes, as the current line does.

A bracketed paste arrives as one read, so a paste shows up all at once.

## Comments

**dimipaun:**

> Agent complained that doing so is a lot of work...

**paulkore:**

> > Agent complained that doing so is a lot of work...
>
> The current state is better than nothing, but not great. The idea was to make the user comfortable enough to press Enter - not have them press Enter in order to be reassured.
