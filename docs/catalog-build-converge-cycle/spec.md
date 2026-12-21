# New project: catalog image build and converge wait on each other

Owner: Dimi Paun. Written 2026-12-21 from the owner's words: "create spec for issue 6116", the issue below, as filed, unchanged.

## #6116: new project: catalog image build and converge wait on each other (profile jobs need the image, the build needs the repo enrolled)

**Blocks bringing up a new project; workaround below.**

A new project whose default catalog image is built from one of its own repositories cannot be brought up: the image build and the cloud converge each wait on the other.

## Steps (0.43.0)

1. A fresh project (setup complete). The local config states `profiles` (job profiles) and an `image_catalog` entry, marked default, whose source is a Dockerfile in repository `<ws>/<tools-repo>`.
2. `fugaro project repos add bitbucket/<ws>/<tools-repo> --allow-list-only` (so the credentials service will mint the build's clone token).
3. Any command that converges the installation (`accounts add`, `secrets set`, `fugaro update`) fails:
   ```
   Error: Error waiting to create Job: ... Image '<region>-docker.pkg.dev/<gcp-project>/fugaro-shared-images-<hash>/catalog-<entry>:latest' not found.
     with module.profile_job["fugaro-p-standard-<entry>-<hash>"].google_cloud_run_v2_job.this
   ```
   `infra.ProfileJobs` plans one job per (profile, catalog entry), and every job names `catalog-<entry>:latest`, which no build has produced yet.
4. `fugaro image build <entry> --no-wait` refuses:
   ```
   fugaro: the catalog entry <entry> is read from <ws>/<tools-repo>, which is not a repository this project records: apply its root with fugaro update in its checkout
   ```
   (`catalogNoRepo`, `internal/cli/image_build_catalog.go`). Recording the repository means enrolling it, which converges the installation, which fails at step 3.

So the image cannot be built before the repository is enrolled, and the repository cannot be enrolled before the image exists. (Here the source repository's `fugaro.yaml` also still names the old project, which makes the full enrolment impossible anyway until it is switched, but the cycle stands without that.)

## Workarounds

- Copy a built image of the same entry from another project into `catalog-<entry>:latest` of the new project's shared-images repository, then converge.
- Or remove `profiles` from the local config, enrol the source repository, build, put `profiles` back and converge.

## Expected

Either is enough:

- the converge plans no profile job for a catalog entry whose image does not exist yet (and says so in one line, naming `fugaro image build <entry>`), creating it on the run after the first build; or
- a catalog build does not require the source repository to be enrolled: the published `allow_repos` entry (what the credentials service already checks before minting the clone token) is sufficient.


