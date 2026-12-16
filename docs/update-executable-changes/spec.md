# Update: the layer stage's executable-changes refusal

Owner: Dimi Paun. Written 2026-12-16 from the owner's words: "create a spec for issue 5779", the issue below, as filed, unchanged.

## Issue #5779: update: the layer stage refuses with --executable-changes, a flag update does not have

Filed by Paul Korepanov.

**0.42.1.** `fugaro update` stops at its `layer` stage when the local layer file changes a profile's `commands`, and its error names a flag that `update` does not have:

```
✖ layer
Error: nothing was published: the layer changes commands or image steps (shown above); review them, then run again with --executable-changes
...
Failed in 165.5s. Rerun fugaro update to resume at layer.
```

```
$ fugaro update --executable-changes
fugaro: unknown flag: --executable-changes
```

The flag is `fugaro config publish`'s. The update's layer stage calls `publishLayer` with `executable` hard-coded to `false` (`internal/cli/init_layer_stage.go:796`), so the refusal text from `internal/cli/config_publish.go:462` sends the owner to a flag of a command they did not run.

The change was the removal of one `export` line from each profile's `commands.test`. Also, the update's log file holds no banner listing the changed keys, so "shown above" points to nothing there.

**Expected.** One of:
- `fugaro update` takes `--executable-changes` and passes it through to the layer stage.
- The refusal names the command that does: `fugaro config publish --executable-changes`, then `fugaro update` to finish the remaining steps.

The banner naming the changed keys should also reach the update's log.

