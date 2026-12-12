# Catalog images: mirror a Dockerfile's external downloads in the project's bucket

Owner: Dimi Paun. Written 2026-12-12 from issue #5273, quoted verbatim below.

## Issue #5273: Catalog images: mirror a Dockerfile's external downloads in the project's bucket

## What

Let a catalog entry declare the external files its Dockerfile downloads, each pinned by checksum, and have Fugaro keep a copy of each in the project's own bucket, so every rebuild of the image reads the copy instead of the upstream server.

```yaml
images:
  catalog:
    backend:
      source: { dockerfile: ..., path: image/Dockerfile }
      downloads:
        - url: https://archive.apache.org/dist/kafka/3.8.0/kafka_2.13-3.8.0.tgz
          sha512: 0a33b7be...
        - url: https://repo1.maven.org/maven2/org/mock-server/mockserver-netty-no-dependencies/5.15.0/mockserver-netty-no-dependencies-5.15.0.jar
          sha256: ...
```

The Dockerfile reads them from a named build context instead of the network, keeping its own checksum check:

```dockerfile
RUN --mount=from=downloads,target=/downloads \
    tar -xzf /downloads/kafka_2.13-3.8.0.tgz -C /opt/kafka --strip-components=1
```

## Why

A catalog image that installs servers from upstream archives downloads them again on every build: Cloud Build starts each build with an empty Docker cache, and a new base image invalidates every layer after `FROM` in any case, so a release's `fugaro update` (which rebuilds the catalog FROM the new base and waits for it) pays every download in full.

Upstream archives are slow and vary: the same 121 MB tarball from `archive.apache.org` took 12 s in one build and ran at about 68 KB/s (some 30 minutes) the next day, holding the update's `catalog-images` stage for most of an hour with no output. Older releases often exist only on such archive servers. The bucket is in the build's own region and is read at network speed.

## Proposed behaviour

- **Content-addressed copies.** Each file is stored once under the runs bucket (for example `mirror/<sha256>`), named by its checksum; the URL is only where it came from. A checksum is required: an entry without one is refused at validate.
- **Fetched once.** On a miss, the build (or `fugaro image add`/`update`, before submitting it) fetches the file from its URL, verifies the checksum, and writes the copy; every later build reads the copy. A copy whose bytes do not match is never used.
- **Handed to the build as a named context** (`--build-context downloads=...`), so the Dockerfile opts in per file and works unchanged outside Fugaro by downloading instead.
- **Kept while referenced.** The bucket's lifecycle rules must not expire a copy some catalog entry still names; one no entry names may expire like any other object.
- `fugaro image ls --json` lists each entry's downloads and whether its copy exists.

## Notes

- Not a layer cache: it removes the external dependency, and helps on a base upgrade, where no layer cache can.
- The copy is exactly as trustworthy as the pinned checksum; the build account may write only under its own mirror prefix.
- A transparent alternative (an HTTP proxy in the build that serves mirrored URLs) would need no Dockerfile change, but intercepting HTTPS means a CA in the build; the named context is simpler and explicit.

