# Fixes after 0.41.0

Owner: Dimi Paun. Written 2026-12-14 from the owner's words: "let's create a spec for" the five issues below, as filed, unchanged.

## Issues

### #5498: A run's title from a brief keeps the '# Task:' prefix (runs ls, watch, PR title)

**0.41.0, `fugaro run --task-file brief.md` with no `--title`**, where the brief starts with the documented `# Task: <title>` line. The run's title keeps the markdown prefix:

```
$ fugaro runs ls --json | jq '.runs[].title'
"# Task: Add \"Hamster\" at the bottom of readme.md"
```

`runs ls`, `watch` and the pull request title all show `# Task: …`. `task.Spec.TitleLine` falls back to the prompt's first line as it stands. Only the follow-up path (`internal/cli/followup.go`) strips `# Task:`.

**Expected:** a title taken from the brief's `# Task:` line is the text after the prefix, on every surface.



### #5502: settings set: a plain value on a string-list key fails the read-back with a YAML error instead of naming --add

**0.41.0, `fugaro settings set` on a string-list key, given a plain value instead of `--add`.** The command gets as far as editing the file, then fails the read-back with a YAML error:

```
$ fugaro settings set followup.trusted <account-id> --layer local
fugaro: …/projects/<project>.yaml would not read back after the edit: local config: yaml: unmarshal errors:
  line 149: cannot unmarshal !!str `<account-id>` into []string
```

Nothing is written (the read-back catches it), but the message doesn't name the fix. The help does say "A string-list key takes --add V or --remove V instead of a value", but the user only finds that out by reading it.

**Expected:** the command refuses before editing, in one line that names the fix, for example `followup.trusted is a list: use --add <id> (or --remove)`. Every string-list key should do the same (`git.pr.labels` and the others in the settings registry).




### #5505: Final verify re-runs the whole suite on the same commit an earlier passing verify already covered

**0.41.0, a run whose review finds nothing.** The final test verify re-runs the whole suite on the commit the agent's own verify just passed. A Maven repository with 441 tests:

```
verify 2  kind=test scope=since  head=73cc52b9…  clean_tree=true  tests=441  passed  187 s   (agent, implement)
verify 3  kind=test scope=run    head=73cc52b9…  clean_tree=true  tests=441  passed  160 s   (runner, finalize)
```

The head, the tree and the test command are the same, and the suite isn't sharded. The second run proves nothing the first didn't and adds about 45% to the run's wall time. On a repository with a 20-minute suite, it costs 20 minutes of every ready run.

**Expected:** the final verify records the earlier result as its own when a test verify in the same run:
- was the runner's own `fugaro verify test`, not a claim by the agent;
- passed on the same head SHA with a clean tree;
- ran the same command;
- ran no narrower scope (no `--shard`, no `--rerun-failed`).

It still runs when any of these differs: a later commit, a dirty tree, a narrowed or sharded run, or a failure.

Before reusing, it should check that the earlier verify measured against the same base as the final one does. A base that moved, or a `scope=since` that excluded anything, means running again. The record should say the result was reused, and from which verify.



### #5506: watch: 'Ready for your review' never drops a declined or merged Bitbucket pull request (the gh check is GitHub-only)

**0.41.0, `fugaro watch` on a Bitbucket project.** Two pull requests that runs left ready were then declined in Bitbucket. `fugaro watch` still lists both under "Ready for your review (2)", and the run records still say `pr_state=ready` (`pr_status_at` is when the run finished).

The ready list's merged/closed check (`internal/watch/prstate.go`) asks the operator's `gh`. It accepts only `https://github.com/<owner>/<repo>/pull/<n>` and skips a Bitbucket URL on purpose. So on Bitbucket:
- every declined or merged pull request stays in "Ready for your review" until it ages out of the window;
- the list grows with every run;
- `watch --help` says the list "drops a pull request that is already merged or closed", which isn't true for Bitbucket.

**Expected:** the check covers Bitbucket pull requests too. For example, read `GET /2.0/repositories/<ws>/<repo>/pullrequests/<n>` (`state`: `OPEN`, `MERGED`, `DECLINED`, `SUPERSEDED`) through the credentials service's Bitbucket proxy, which the CLI's other person reads already use. Cache it the same way, and on any failure leave the row listed, with the one note.

Once a merged or declined state has been read, it could also be written back to the run record (`pr_state`), so `runs ls --pr` and the console agree with what watch shows.

Until then, `watch --help` should say the check applies to GitHub only.



### #5508: Fence: commands run as uid 0, so PostgreSQL (initdb) refuses to start, including fugaro-services' own postgres

**0.41.0, a cloud run whose test command starts PostgreSQL.** Every fenced command runs as uid 0 of the fence's user namespace (`unshare -U … -r`), and PostgreSQL refuses to run as root:

```
initdb: error: cannot be run as root
initdb: hint: Please log in (using, e.g., "su") as the (unprivileged) user that will own the server process.
fugaro verify test #4: FAILED (exit 1, 41 tests, 0 failures)
```

The same applies to Fugaro's own `fugaro-services`. Its header says it runs services "as the calling (non-root) user". The fence's entry runs `fugaro-services start` inside the namespace for a catalog entry's `services` (`fence.startServices`), so its `initdb` runs as uid 0 and fails the same way. Any catalog entry or workflow that needs `postgres` can't get it on a cloud run. Other tools that refuse root (or behave differently as root) are affected too.

#5289's fix gave uid 0 a passwd home. That fixed `user.home`, but the process is still root as far as any tool can tell.

**Workaround, tested.** A nested user namespace inside the fence maps its uid 0 to an unprivileged uid for the servers alone. The network namespace is shared, so the fenced tests still reach them on loopback:

```
unshare --user --map-user=1000 --map-group=1000 <start the servers>
```

In a fence-like namespace (`unshare -Urn`, loopback up), this started postgres, kafka, localstack and mockserver, and a uid-0 `psql` in the outer namespace queried postgres.

**Expected:** fenced commands run as the image's run user, not 0. Map the run user's own uid in the fence (`--map-user=<uid>`, or `--map-current-user`) instead of `-r`, keeping the passwd entry it already writes. If uid 0 has to stay, `fugaro-services` (and the docs, for a repository's own scripts) should start its servers through a nested namespace like the one above.


