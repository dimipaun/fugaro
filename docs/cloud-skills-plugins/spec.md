# Fugaro: Skills and Plugins in Cloud Runs

## Goal

Let users run their usual Claude skills and plugins inside Fugaro cloud runs, so a cloud run behaves like their local setup.

## Scope

| Item | In / Out | Notes |
|---|---|---|
| Repo-level skills | In (free) | Come with the repo clone. Nothing to build. |
| User-level skills | In | Own slot, mounted at run time. |
| Plugin skills and commands | In | Same mounted slot as user skills. |
| Plugin hooks | In | Local code only (format, lint). No network. |
| MCP servers | Out | Not needed for coding runs. See rationale. |

## User-level skills

- Stored per user (or project) in the Fugaro bucket, separate from images.
- Mounted into the Claude config location at run start.
- Baking skills into an image still works as a fallback, but is not the recommended path.
- Why not images: images are the toolchain and change rarely; skills change often. Keeping them separate avoids image rebuilds on every skill edit and keeps concepts orthogonal (same skills across many images without copying).

## Pinning

- At job launch, Fugaro snapshots the user's skill folder.
- Each file is hashed; the list of hashes is saved with the job as a lockfile.
- Files are stored in the bucket by content hash, so identical files are stored once.
- The run mounts exactly that snapshot, not the live folder.
- Reruns read the same lockfile and get the same skills, even if the user has edited them since.
- Normal launches take the latest skills; the pin matters for debugging and reruns.

## Plugins

- A plugin is treated as a bundle: skills, commands and hooks go into the mounted slot.
- Hooks run inside the sealed box, with no network access.
- MCP servers bundled in a plugin are not started.

### Why no MCP servers

- Context gathering (Linear, Jira tickets, etc.) happens in the user's own agent, which builds the spec, breaks it into tasks and launches them on Fugaro.
- A good spec already contains what the run needs.
- Keeping MCP out means no egress fence holes, no API keys in the box, and runs that are easy to reproduce.
- Revisit only if real demand shows up.

## Large cached artifacts (Graphify case)

Some tools produce large artifacts that are expensive to rebuild, such as a Graphify graph stored in Git LFS.

- Clones must fetch LFS objects explicitly (not pointer stubs), including through the Bitbucket proxy.
- Cache LFS objects in the Fugaro bucket, keyed by object hash, to avoid re-downloading on every ephemeral run.
- Coding runs use the graph read-only. A slightly stale graph is fine for navigation.
- Coding runs must not rebuild the graph, to avoid conflicting large graphs across branches.
- Rebuilding is its own Fugaro job (nightly, weekly or on demand): run the update, commit the new graph to LFS.

## Nice to have

- Scan uploaded skills for pasted secrets or keys and warn the user.
