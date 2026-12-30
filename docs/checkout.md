# Where the code comes from

Every workflow runs in a Cloud Run job whose image is **the project's catalog entry** — the one the workflow's `image_name:` or `needs:` names, else the project's `repo_images` map (keyed `provider/owner/name`), else the catalog's default. A task cannot choose its job's image. `workflows.<name>.checkout` — `baked`, `clone` or `shared` — is a retired key: `fugaro validate` and `fugaro update` warn about it and nothing reads it, like `image:`, `dockerfile:`, `rebuild:` and `resources:` beside it ([repo-settings.md](repo-settings.md)).

The run gets the repository one of two ways, and it decides from the tree the image holds, never from a value in the job's environment:

- a **baked copy**, when the entry's build put one in the image: the run opens it and moves it to the task's ref;
- a **blobless clone** into a fresh directory, when the image holds no usable copy.

Whether an image bakes a repository is the project's `bake_repos` answer, not a workflow key.

## The baked copy

A baked copy is a full clone of your repository at the branch the entry was built from, baked into its image. At start the run opens that checkout and moves it to the task's ref, which costs one incremental fetch. The checkout is never wrong, only older, so a stale image costs time, not correctness.

**What is in the image is a cache.** It is a head start — the repository's objects, and whatever warmed the runtimes — and it is never a permission: what a run may reach is decided by the credential layer, and which job it lands in by the job shape its workflow selects. **Every repository runs on the shared job its job shape serves**, and the job's image is the catalog entry the deployment gave that job.

What a build buys is warm caches: the runtimes from your `mise.toml`, the entry's own build steps, and whatever your build leaves behind. A repository that needs a system package, a service or a Dockerfile needs an entry whose build installs it; the `images` skill (`/fugaro:images`) proposes such entries.

### When the baked copy is unusable

What the run works on is the checkout the job's image holds, and the run decides it from that tree itself. The tree is this run's when its `origin` is this repository's — a `pushurl`, a URL rewrite or a remote named after another URL is refused too, since a push is what would carry the branch away — and it works there after the one fetch above.

With no tree at all, with another repository's, with one it cannot read, or with one whose fetch or checkout fails, the run does not stop: it logs one line, removes the tree before the agent starts, and clones this repository into a fresh directory — the blobless clone below. A tree that is not this repository's is never readable by the agent.

`FUGARO_CHECKOUT`, which a job deployed by an older fugaro carries, is **ignored**: a launcher-writable value must not decide where the run's code comes from.

**None of this is a list of steps to run by hand.** Enrolling a repository in the project — the checkout's `fugaro.yaml` read, this machine's `repos:` entry, its entry in the published allow-list, the policy publish that carries it, and the project's jobs deployed from the checkout with their `run.invoker` grant — is one command, `fugaro project repos add <owner/name>`, which prints its plan and proceeds without asking. It is resumable: over a repository already enrolled it writes nothing and says so per step, and over an enrolment a failure left half done it does the missing steps and leaves the finished ones alone. `fugaro project repos status <owner/name>` is the doctor that says whether every fact deciding a launch is in place and names the one command each failing row wants, and `fugaro project repos rm <owner/name>` is the inverse — it takes the enrolment away and keeps the repository's Terraform state and its root's own IAM members, naming both what it removes and what it leaves.

## The blobless clone

A run whose image holds no usable checkout clones the repository itself. What it pays is at start-up:

- a **blobless clone** of your repository (`git clone --filter=blob:none --no-checkout --single-branch`): the commits and trees, not the file contents, which are fetched as the checkout of the task's ref needs them. It is never a shallow clone: checkpoints, follow-ups and `merge-base` need the whole history;
- **`mise install`**, when the checkout has a root mise config (`mise.toml`, `.mise.toml`, `mise/config.toml`, `.mise/config.toml`, `.config/mise.toml`, `.config/mise/config.toml`, `.tool-versions`, or a `conf.d` fragment in `mise/conf.d`, `.mise/conf.d` or `.config/mise/conf.d`). It runs as the runner's own user, from the checkout, and then checks `mise ls --current --missing`, failing the run if a declared tool is still missing. It does *not* inherit the run's whole environment: the model credentials, the gateway's provider keys, and every variable Fugaro's own — including the git-provider credentials it clones and pushes with (`FUGARO_GITHUB_APP_PRIVATE_KEY`/`_FILE`, `FUGARO_GITHUB_APP_ID`, `FUGARO_BITBUCKET_TOKEN`) — are removed, because a tool's install script is code your repository chooses; and `GITHUB_TOKEN` is set only for a first run or a review run of a GitHub repository, never for a follow-up — which runs the pull request branch's own mise config. That is not a hard boundary, and does not pretend to be. What mise is not given is the runner's `/proc`: it runs under the namespaces every repository-controlled process of a cloud run gets (`internal/fence`) — a PID namespace and a `/proc` of its own, so `/proc/<pid>/environ` is out of its reach — with one exception, the network namespace, which it keeps because `mise install` is a download and a fence's own network namespace has no route out of it at all: without the run's, mise's first lookup fails with "Temporary failure in name resolution". The metadata server rides along with that route — it is also the resolver a GCP container is handed, at 169.254.169.254 — so it stays reachable from mise, the same accepted residual the agent has (design `m9-budget-and-dashboard.md`, D2). What the environment rule above does is keep the credentials out of the tool's environment and out of what the tool forgets to handle carefully. Its time is recorded as its own stage, `provision`, in `result.json` and in the dashboard, and it is bounded at ten minutes.

The dependency warm-up is the agent's job (or your `commands.build`).

Inside every fence the passwd agrees with `$HOME`: the entry bind-mounts a copy of `/etc/passwd` whose uid-0 line carries `$HOME`, so Java's `user.home` and every tool that reads its home from passwd finds `$HOME/.m2` and the rest.

A fence whose image's catalog entry declares an `egress` list also bind-mounts a copy of `/etc/hosts` mapping each listed host to the fence's own loopback, where a relay carries it to the runner that checks the list.

### What is and is not in the checkout

The blobless clone holds the file contents of the revisions it has needed and no others: the one the run checked out (the task's ref for a first run, the pull request's branch for a follow-up, the base branch and then each reviewed head for a review run) plus what the runner fetched before the agent started. Everything else is fetched on demand, through `origin`.

An on-demand fetch goes to `origin` with whatever credentials the caller's git has, and the agent has none of its own in the two modes that read someone else's work — a **follow-up** and a **review run** (the agent environment is an allowlist, and the git credentials are not on it). On a **private** repository, then, a read of file contents nobody fetched fails with `could not fetch <oid> from promisor remote`. (A first run's agent is given the run's git credentials, so it fetches what it needs for itself.)

So the runner fetches, before any stage starts and with the credentials it holds, the file contents the agent is pointed at:

- **the branch's diff against the base**: `git diff origin/<base>...HEAD`, the command the review prompt names — its base side, at the merge base, is what no checkout of the branch brings in. `<base>` is the run's own base of work, not the repository's default branch: the ref a first run was cut from (`--ref`), the base branch the pull request targets *now* for a follow-up (read from the provider, so a retargeted pull request prefetches its new base), and each reviewed pull request's own base for a review run (`internal/runner/diffbase.go`, `diffBase`). A run started from another branch on a repository whose `git.base_branch` is still `main` therefore fetches — and reviews — the branch it was cut from, not the whole of `main`'s divergence from it;
- **the branch's own commits**: `git log -p origin/<base>..HEAD`, `git show <a commit of the branch>`, `git diff HEAD~1`. Reading a pull request commit by commit is the other thing a reviewer does, and an earlier revision of a file the branch changed again is not in the branch's tip;
- **the diff against the base tip**: `git diff origin/<base>`, for when the base branch has moved on since the merge base.

The base ref itself is fetched as well, before those three, whenever it is not one bootstrap already brought in: a blobless clone carries the remote's default branch alone (`--single-branch`), so a run started from another branch, a follow-up whose pull request was retargeted, and a review run reviewing a pull request that targets any other branch all name an `origin/<base>` that only that fetch creates — without it the prompt's range, the review input and the reviewer's own `git diff origin/<base>...HEAD` resolve to nothing (`internal/runner/diffbase.go`, `fetchDiffBases`).

What is still not there: `git blame`, and `git show <old-revision>:<path>` for a revision nobody fetched — the file contents of revisions outside those three sets (an earlier revision of a file the branch's own commits did not touch, another branch, the rest of the base branch's history). On a private repository those fail where a baked copy that holds every object answers them. Treat a blobless checkout as a checkout for the branch you are working on, not as a full local mirror.

The fetching costs a few more calls per run, and the two that read the pull request's own commits and its diff against the base grow with the pull request — the files it changes — rather than with the repository. The third, the diff against the base tip, also brings in the base's side of everything the base branch has changed since the merge base, so on a busy base branch it is the largest of the three.

## A launch with no checkout of the repository

A launch's job is decided from the repository's own `fugaro.yaml` at the ref the run checks out: the job shape a workflow selects with `job_shape` says which shared project job it belongs on. The job shape is in the repository's file and in no job's environment; the job's `FUGARO_CHECKOUT` mark, which no release writes any more, says nothing ([above](#when-the-baked-copy-is-unusable)). Run `fugaro run` in the repository's checkout and that file is read out of the checkout, with no credential at all. A launch from a machine that holds no checkout of the repository gets the same file another way — the console's launches always run in the app's own empty directory, and so does `fugaro run --repo …` typed anywhere else — and the order below is the whole of it:

- **A run being continued reuses the job that run recorded.** `fugaro run --retry` and `--pr N` re-launch the workflow of the run they continue, so the job they target is the one recorded in that run's `launch.json`, when the project's published policy computes that name as a shared job. The record decides the *job* and nothing else: the launch's own gates still read the ref's `fugaro.yaml` — the workflow's `job_shape` is judged from it — so a continuation outside a checkout reads that document and meets the same refusal a first launch does.
- **Otherwise the ref's `fugaro.yaml` is read through the installation's credentials service**, as you, the operator: on that one path the service mints a read-only token for that repository and the launcher reads that one file at the ref the run checks out. The CLI holds no provider credential of its own for it, no App key and no environment variable ([git-providers.md](git-providers.md)), and the read is refused in a coding agent's session, as every read made with your own credential is. An installation with no credentials service has nothing to make the read with, so its launches outside a checkout refuse and name the checkout — the limit stated plainly, with the checkout as the way out.
- **A policy that defines no job shape for the repository's provider, or a job shape that does not admit the repository, proceeds on the per-repository job**, which is the same job the checkout path gives for the same repository. A provider no shared job serves is no longer part of that — the shared job takes Bitbucket beside GitHub — so what leaves a launch here is the published policy rather than the provider, and there is no shared job for the document to decide anything about.
- **A Bitbucket repository is read at Bitbucket.** The forge is the repository's own entry's `provider` and nothing else: the service has a Bitbucket read path beside its GitHub one, so a Bitbucket launch reads the ref's `fugaro.yaml` through the Bitbucket API with the read-only token that route mints, and its local entry needs no App ID. That value is the **GitHub** read's own, and a GitHub repository whose entry records none keeps the refusal it had, naming the missing value and the repository's checkout.

Falling back to the deployed job's own `FUGARO_CHECKOUT` — or to its image being `base_images.base` — cannot close this: the mark says nothing at all, and the image says only whether a checkout is baked into it, while the workflow's `job_shape` is in the repository's file and nowhere in the job's environment.

Everything else is **refused**, naming the cause and the checkout as the way out. A read that fails is not a reason to guess: a run placed on a job the project's policy did not choose carries no job shape, and nothing downstream catches it. An installation that has published no job shapes is untouched — there the per-repository job is the only job there is — and so is a ref whose tree carries no `fugaro.yaml`: such a repository selects no job shape.

## Known gaps

One smaller gap is carried from this feature's review and is **not** closed yet:

- **The base-image freshness check reads your local config.** `fugaro run` compares `base_images.base` as *your* `fugaro.yaml` names it, not the image the deployed job actually runs, so a job whose image drifted (an update that has not been run, a hand-edited job) is not caught.
