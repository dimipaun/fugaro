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

## Make a craft use a skill

A run can load a skill without using it. List it on a craft (`coder`, `review`, `senior-review` or `security-review`) and every stage of that craft loads it first. Review-only, artifact and evaluate runs ignore the lists.

First upgrade every CLI and run `fugaro update`: an older one refuses the key.

**Per installation**, in the project layer, for every repository:

```bash
fugaro settings set agent.crafts.coder.skills --add project:go-style --layer project
```

```yaml
defaults:
  agent:
    crafts:
      coder: { skills: [project:go-style] }
```

**Per repository**, in its `fugaro.yaml`, then commit and merge:

```bash
fugaro settings set agent.crafts.senior-review.skills --add edge-review --layer repo
```

```yaml
agent:
  crafts:
    senior-review: { skills: [edge-review] }
```

- A published skill is `project:<name>`, a plugin's `<plugin>:<name>`, a repository's or the image's `<name>`.
- The project's list comes first. A repository adds to it and never removes. Crafts do not share lists.
- Name few, 10 at most: each costs tokens in every stage of its craft.
- Put a heavy review skill on `senior-review`: `review` is the cheap, repeated loop and often does not run.
- Leave out a skill that asks the user questions, or that `agent.review` already runs. One marked `disable-model-invocation` is never loaded.
- A skill that is not found stops nothing: the log and the pull request say so.
- A pull request can change a repository skill its own reviewer follows; a published one does not come from the branch. See `SECURITY.md`.

## What never starts

No MCP server runs in a cloud run: every stage passes `--strict-mcp-config`. A plugin's `.mcp.json` and `mcpServers` are dropped when the run lays it out, and the repository's own `.mcp.json` is ignored.

Hooks a published plugin declares do run, on every repository's runs. Whoever can publish can run code in every run; see `SECURITY.md`.

## The fallback

A skill that must reach every run without a publish can be baked into the repository's image instead (the `images` skill). The published set is the default because it changes without a rebuild.
