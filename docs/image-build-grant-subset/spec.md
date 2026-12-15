# image build: a Bitbucket catalog build fails at credential when repo_images puts 2+ repositories on the entry

Source: issue #5650 (as received).

## What happened

On 0.41.2, `fugaro update`'s catalog rebuild failed at the Cloud Build `credential` step:

```
fugaro: the proxy grant pairs 2 repositories and this build asked for 1: it is held to exactly the ones asked for
```

Setup:
- a Bitbucket project;
- one catalog entry, sourced by Dockerfile from repository A;
- `repo_images` puts A and B on that entry (B was added with `fugaro image map set`).

The build asks for A alone and the service's grant pairs A and B.

## Cause

The two halves disagree on the grant's contract.

- **Service:** `answerBuildGrant` (`internal/credsvc/buildtoken.go`) pairs the entry's whole repository set ("The pairing is the ENTRY's repositories and not the request's subset … The request's own narrowing is what the build's clone step checks out").
- **Build step:** `writeBuildGrant` (`internal/cli/gitcred.go`) refuses unless the grant's repositories equal the request's exactly ("the repositories it pairs are exactly the ones this step asked for").

So any entry that `repo_images` maps two or more repositories onto cannot be built, unless the build asks for all of them.

## Expected

One contract on both sides, with a test that builds an entry mapped onto several repositories. Either:
- the step accepts a grant that is a superset of its request, which the service's comment says is the design; or
- the service answers the request's subset.

## Workaround

Keep a single repository on the entry in `repo_images`, the Dockerfile's source, and publish the policy. A launch reads `workflow_images`, not `repo_images` (#5530), so runs are unaffected.

