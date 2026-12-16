# Image build source

Owner: Dimi Paun. Written 2026-12-15 from the owner's words: "create a spec for issue 5658", the issue below, as filed, unchanged.

## Issue #5658: image build: name the source ref and commit a catalog build is built from

## What happened

On 0.41.2, a Bitbucket project has one catalog entry, sourced by Dockerfile from a branch of another repository. Its image was built twice, and neither build said which commit it built:

1. **`fugaro update`'s catalog stage** rebuilt the entry on the new base image ("1 catalog image(s) rebuilt FROM this release's base image"). It rebuilt the commit of the entry's last build, not the head of its branch. Only an earlier warning hinted at this ("<entry> is at a different commit than its last build; run `fugaro image build <entry>`"). The rebuilt image therefore lacked a script change pushed to the branch, and the next run's test verify failed on it.
2. **`fugaro image build <entry>`** prints only "Cloud Build build … submitted". The Cloud Build substitutions carry `_BASE_BRANCH` but no commit, and `fugaro image ls` shows the digest but no source commit. Whether this build took the branch head, a checkout's HEAD, or the last-built commit is not visible anywhere a person looks.

## Expected

Every catalog build, from `image build` and from `update`'s catalog stage, names its source in one line, at submit and at the end:

```
<entry>: building <owner>/<repo>@<branch> at <short sha> (branch head | checkout HEAD | last build's commit)
```

In addition:
- `fugaro image ls` (and `--json`) shows each entry's built source commit beside its digest.
- `update`'s catalog line says when it rebuilt the last-built commit while the branch has moved on, and names the command that builds the head.

## Why

The commit decides what the image contains. Without it, a person cannot tell whether a pushed fix is in the image short of running a task and reading its verify output.

