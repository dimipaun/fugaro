# git.pr.title_pattern: hold pull request titles to the team's required shape

Owner: Dimi Paun. Written 2026-12-22 from the owner's words: "let's create a spec for issue 6151", issue #6151 (filed by Paul Korepanov) as filed, unchanged.

Many teams require a fixed shape for pull request titles, enforced by a merge check on the host. A common one is a ticket key or an explicit "no ticket" marker:

```
[ACME-1234] Add a currency rounding helper
[NO TICKET] Fix the retry delay in the poller
```

A Fugaro run's title is the agent's `pr.md` first line, else the brief's `# Task:` line (`rawPRText`, `internal/runner`). Nothing holds either to the team's shape, so a run's pull request can fail the merge check, and runs on the same project come out inconsistent: an agent may copy a prefix it saw in `git log` (sometimes without the ticket number), or write none.

## Asked for

Two keys under `git.pr`, settable in a repository's `fugaro.yaml` and in the project layer's defaults:

```yaml
git:
  pr:
    title_pattern: '^\[(ACME-\d+|NO TICKET)\] '
    title_fallback_prefix: '[NO TICKET] '
```

1. **The agent is told the pattern** in its prompt, so the title it writes in `pr.md` takes the right form (for example the ticket key the brief names).
2. **The runner enforces it** every time it opens or updates the pull request, whatever the title's source: a title that matches is kept; one that does not gets `title_fallback_prefix`; one that still does not match is opened anyway, and the run's report and the pull request's status section say so.
3. **The pattern is checked when written**: `fugaro validate` and the layer publish refuse a regex that does not compile, and a fallback prefix that the pattern itself would not accept.

