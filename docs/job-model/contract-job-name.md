# The job name contract

This is the document of **C-JOBNAME**: the name a run lands on once jobs are keyed by (profile,
catalog entry). It is written against [spec.md](spec.md) item 2 and against
[reconciliation.md](reconciliation.md) F1 and F13, which win where the spec and the findings
disagree, and it names the bytes the launcher, the runner and the installer must all compute.

The derivation is `ProfileJobName` in `internal/backend/gcp/names.go`. This is the rule.

## The name

`fugaro-p-<profile>-<entry>`, for example `fugaro-p-standard-base-cd48e4276865` — the standard
profile on the catalog's default entry.

| Part | What it is |
| --- | --- |
| readable part | `fugaro-p-` + profile + `-` + entry, sanitized the way every name in that package is: a byte outside `[a-z0-9-]` becomes `-`, doubled hyphens collapse, the ends are trimmed |
| hash input | the raw pair under this name's own domain, `"profile\0" + profile` and `entry`; `derive` hashes them and appends 12 hex characters of SHA-256 |
| limit | Cloud Run's 49 characters (`maxJobName`); the readable part is truncated to fit and the hash is always kept, so two long pairs cannot truncate onto one name |
| length | the fixture pair above is 36 characters; a pair that does not fit keeps its hash and loses the tail of its readable part |

The name is **written, never parsed** (`projectStem`'s reason, `internal/backend/gcp/names.go`): the
profile and the entry both hold hyphens, the readable part is truncated, and `fugaro-p-` is also the
legacy stem of an owner named `p` — so a reader that must know which (profile, entry) a run landed on
computes the names it holds from the policy and the project layer's mapping and compares them. A
parse would be a second, weaker rule. Nothing in this tree has a `ParseProfileJobName`.

`TestProfileJobNameCarriesEntry` pins the exact bytes of `ProfileJobName("standard", "base")`,
`fugaro-p-standard-base-cd48e4276865`, so a change to the readable part or the hash input fails a
test rather than a deployment.

## The entry is always present

Every job name carries a catalog entry, **the default one included** (F13). The spec's
`fugaro-p-<profile>` for the base image is retired: the catalog's default entry is the image of every
workflow that names none, so it is the entry those workflows' jobs carry, and it is named `base`
(D2305, the entry `fugaro update` writes on the pinned base image).

An empty entry is refused — the function panics rather than compute `fugaro-p-<profile>` — because
that shape reads as a job of the default entry, and a reader could not tell a job that carries no
entry from one whose entry is the default. A caller passes the entry it means, the default included.

The default entry's own name must be **stable across `fugaro update`** (R-JOBNAME-default of the
plan): the jobs are named after it, and a name an update changes is a job a run in flight cannot be
found on, so the entry moves onto an existing name only by keeping it.

## The triple is another namespace

`ProjectJobName(profile, provider, account)` keeps its shape for as long as the per-account jobs
live: the per-account jobs until J5, and the Batch backend (F11). It hashes
`<profile>\0<provider>\0<account>`; the profile job's name hashes the pair under its own `profile\0`
domain, so the two namespaces cannot collide even for a caller whose bytes could be read either way.
The provider, the account and the `-review` variant (`ReviewVariantSuffix` on the account segment)
belong to that name and not to this one: a profile job carries no forge, no account, no repository
and no review twin — a review is a run on an ordinary profile job, not a job (spec item 7).

## Who computes it

| Side | What it does with the name |
| --- | --- |
| the installer (J2b) | deploys one job per (profile in the policy) × (entry named in the project layer's mapping, plus the default entry) |
| the launcher (J3) | targets `ProfileJobName(profile, entry)` for the workflow's profile and the entry its `image_name` selects |
| the runner (J1) | matches `CLOUD_RUN_JOB` against `ProfileJobName` to place a run, and takes repository, forge, workflow and purpose from the run's identity alone |
| the credentials service (RS7, I-RS) | compares the `job` claim the launcher signed against `ProfileJobName` over the pairs the published policy gives the run's repository, and serves nothing on a name no pair computes |

## The name is one function

The name is the one thing J1's runner and J3's launcher need from the jobs, and both were written
before J2b deployed anything, so C-JOBNAME shipped it first as a seam and I-JOBNAME retired that
seam: `ProfileJobName` is a plain function in `internal/backend/gcp/names.go`, beside every other
name that package computes, and the three sides call it with no second rule between them. The
launcher, the runner and the installer compute one name for one (profile, entry), pinned by
`TestLauncherRunnerInfraAgree` (`internal/cli`).

I-JOBNAME also took the credentials service's own spelling: `credsvc.ProfileJobName` computed
`gcp.ProjectJobName(profile, entry, "")` — the entry where the provider goes, a different string,
which `TestProfileJobNameCarriesEntry` holds apart from the real name. The service compares the
launcher's claim against that and refuses the run, so a second rule there is an honest run refused
at bootstrap; the service now calls `gcp.ProfileJobName` at the one place it compares
(`internal/credsvc/github.go`, `profileJobScope`), and `internal/cli/runscope_e2e_test.go` builds
the claim from that derivation rather than from the service's answer, which is what hid it.

`go test ./internal/backend/gcp/ -run TestProfileJobNameCarriesEntry -count=1`
