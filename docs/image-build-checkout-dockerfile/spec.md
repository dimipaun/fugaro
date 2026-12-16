# Image build: the Dockerfile at the checkout's HEAD

Owner: Dimi Paun. Written 2026-12-16 from the owner's words: "create spec for issue 5698", the issue below, as filed, unchanged.

## Issue #5698: image build: in the entry's own checkout, the Dockerfile copy is read at the branch head, not the checkout's HEAD

## What happens

`fugaro image build <entry>` run in a checkout of the entry's own repository, with no `--ref` and no context, pins the build to the checkout's HEAD (`catalogTarget.commit`, `pinsTheCheckoutHead`). The Dockerfile copy the build reads is still resolved at the head of the definition's branch (`writeCatalogDockerfile` with `t.source()`). When the two commits differ, the image is built from one commit's Dockerfile and another commit's sources.

Read in the code, not reproduced.

## Expected

In that case the Dockerfile is read at the same commit the build clones.

Found while reconciling #5658 (docs/image-build-source, F9, D4313).
