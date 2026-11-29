# The job name contract

This is the document of **C-JOBNAME**: the name a run lands on once jobs are keyed by (profile,
catalog entry). It is written against [spec.md](spec.md) item 2 and against
[reconciliation.md](reconciliation.md) F1 and F13, which win where the spec and the findings
disagree, and it names the bytes the launcher, the runner and the installer must all compute.

Today the name is defined in `internal/backend/gcp/jobname_stub.go`; J2b moves the derivation into
`names.go` and I-JOBNAME deletes the stub (below). Whatever file holds it, this is the rule.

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

## The seam (C-JOBNAME)

C-JOBNAME ships the contract and the name; the jobs carrying it arrive with J2b. The name is the one
thing J1's runner and J3's launcher need from the jobs, and both are written before J2b deploys
anything, so the name answers through a seam:

```go
var ProfileJobName func(profile, entry string) string
```

`jobname_stub.go` holds the derivation and assigns the seam from `init` **only while nothing else
has made one** (`internal/credsvc/provider_wire_stub.go`'s shape, for the same reason: a side written
against a contract runs its own tests against a real signature, not one invented beside it). J2b
lands the real derivation in `names.go` and assigns the seam from its own `init` — `names.go` sorts
before `jobname_stub.go`, so the guard is what keeps the real one standing. I-JOBNAME deletes the
stub file, and the seam becomes the plain function its callers already call, with no call site
changed.

`go test ./internal/backend/gcp/ -run TestProfileJobNameCarriesEntry -count=1`
