# Cross-repository context: usage

- **Fan-out.** `fugaro run --fan-out --repo owner/a --repo-glob owner/*` launches one independent run of the brief per repository selected, all under one batch label (`--batch`, else `fanout-<first run id>`). Every member is judged before the first run starts; a refused one stops the launch.
- **Pinned context.** `--context owner/name@ref` takes a branch or tag, pins it once to a commit, stores `owner/name@<sha>` and prints `ref -> sha`; every run of a fan-out reads that commit ([grammar](context-ref-grammar.md)). A follow-up run carries no context: pass `--context` again.
- **Report.** `fugaro runs ls --batch <label> --report` groups the batch as running, passed and needs attention; `--json` has it under `report`.

On a Bitbucket repository the context is read through the credentials service, read-only ([design](bitbucket-context-design.md)).
