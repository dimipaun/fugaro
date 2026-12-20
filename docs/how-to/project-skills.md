# Project skills in cloud runs

A project can hand every cloud run the same Claude Code skills, commands and plugins. An owner publishes one set; each launch pins the set published at that moment, and the run loads it with `--plugin-dir`. A follow-up pins the latest set, not its parent's.

## Lay out the folder

One folder, three kinds of entry:

- `<name>/SKILL.md`: a skill.
- `commands/*.md`: commands.
- `<plugin>/.claude-plugin/plugin.json`: a whole plugin. `fugaro` and `project` are reserved names.

Anything else at the top is skipped with a note. A symlink, or a file that looks like a secret, refuses the whole publish.

## Publish it

**Per installation**, at your own terminal (an agent session is refused):

```bash
fugaro skills publish <folder>
fugaro skills ls
```

Publishing again replaces the set for every later launch; runs already started keep the set they pinned. Run `fugaro update` once after the release that adds this, so runs may read the store.

## What never starts

No MCP server runs in a cloud run: every stage passes `--strict-mcp-config`. A plugin's `.mcp.json` and `mcpServers` are dropped when the run lays it out, and the repository's own `.mcp.json` is ignored.

Hooks a published plugin declares do run, on every repository's runs. Whoever can publish can run code in every run; see `SECURITY.md`.

## The fallback

A skill that must reach every run without a publish can be baked into the repository's image instead (the `images` skill). The published set is the default because it changes without a rebuild.
