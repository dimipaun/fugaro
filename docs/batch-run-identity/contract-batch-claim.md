# The claim's attestation and the registration (C1)

**Since #7807 the credentials service creates the Batch job and records its id itself**
([cloud-batch-launch](../design/cloud-batch-launch.md)). No launcher names a job in a ticket ask or
registers one.

Task **C1** of [implementation-plan.md](implementation-plan.md), re-cut by LM19 of
[launcher-does-not-mint](../launcher-does-not-mint/README.md). What it states is **R1** (the shape
of K4: the ticket asks for a run's identity while NAMING the Batch job the launcher is about to
create, the run claims with its VM's identity token, and the service serves the identity only to a
VM of that job), **R18** (the attestation is the run's own, and a record that names a job is
refused without one), **R19** (the issuance record's two writes: the job with the ticket, the job's
id by the registration) and **R20** (a roster service account's run attests exactly as a person's
does), with **D3108** (the launcher registers the job it wrapped for, and a re-created job is
refused by its id), **D3114** (a record that names a job and carries no attestation is refused),
**D3123** (the caller classes) and **D3102** as amended (the service's reads) behind the rules.
**U1**, **O1** and **Check 830** are the one fact it states instead of naming: which Google-made
fact links a VM to its job, and which read cross-checks it, are the owner's settlement of
2026-11-29 after Check 830's runs, and the link's own section below carries it
([reconciliation.md](reconciliation.md)).

The Go is `internal/identitywire/batchclaim.go` (the attestation's shape, the
job's name and the `VMIdentity` interface), `internal/identitywire/wire.go`
(the two fields the two bodies gain and the two the record gains), `internal/credsvc/identity_config.go` (the link's field on the service's
identity configuration, and the rule D3114 states) and the launch route's two writes of the record
(`internal/credsvc/launch_start.go`, `launch_batch.go`; R19).

**This contract does not touch the merged key-release wire.** It was
[BR23](implementation-plan.md)'s to retire, and it is gone: nothing here reads it.

**BR1** (the launcher), **BR2** (the claim's attestation and the route that serves it), **BR3**
(the link from a VM to its job), **BR4** (the runner's claim, merged), **BR12** (the documents),
**BR13** (Check 831), **BR17** (the registration's route and its mount), **BR22** (the deploy
input) and **I1** (the wiring) are written against this document. A side that finds it wrong or
incomplete raises a change request
([docs/contract-first-decoupling](../contract-first-decoupling/spec.md)) rather than working
around it.

## The two fields the wire gains

The claim's wire is the merged C1 of the launcher plan (`internal/identitywire/wire.go`, its
`contract.md`), and this plan adds exactly four fields to it: two on the bodies, two on the record.

| Body | Field | Written by | Empty means |
| --- | --- | --- | --- |
| `TicketRequest` | `job` (`JobName`) | nobody: the ticket route refuses an ask that names a job | the only ask the route serves |
| `ClaimRequest` | `attestation` (`Attestation`) | the run, in its claim | a Cloud Run launch: the claim is the release behind's, byte for byte |
| `Record` | `job` (`JobName`) | the launch route, with the ticket and before the create (R19) | a Cloud Run run's record |
| `Record` | `job_id` (`string`) | the launch route, once, after the create (R19) | a record that names no job, or one whose job's id is not recorded yet |

- **Both body fields are `omitempty`**, and that is a fact about a bridge and not a tidiness: a
  Cloud Run launch of this release sends the bodies of the release behind, and a runner of this
  release that sends an attestation to a service of the release behind is refused **by name** — the
  strict decode (`DecodeStrict`) names the field it does not know, which is the second trigger the
  CLI and the runner read (F37, R7).
- **The job's name is the platform's own**: `projects/<project>/locations/<location>/jobs/<job>`. The
  launch route derives it from the run. Whether the project holds such a job is a read and never a
  parse.
- **The attestation is the VM's identity token, whole, in the metadata server's full format**
  (U2). The full format is the point of the read: its **signed** claims carry the instance's id,
  name, project and zone (D3101), which is the fact the link is made of. It is a credential of the
  VM and is treated as a secret everywhere (R7): it reaches no log line, no error, no audit line and
  no record — `Record` keeps no copy of it, exactly as it keeps no copy of the ticket or the nonce.
- **What a Batch job carries is the one-time ticket, and no other thing of a launch's is ever a
  job variable** (D3115, LM19 re-cut; Check 830's `u3-marker` finding, accepted). A job's variables
  are published — Cloud Logging, the instance's metadata and the `CreateJob` audit record all carry
  them — and that is accepted because a printed ticket is worth nothing without the recorded job's
  own VM, which is the only VM the claim is served to (the link, below). The attestation is never a
  variable, and no key and no wrapped blob ever is: the ticket is the only thing of a Batch launch's
  that rides as one.
- **The record's `job` is written with the ticket, before the create**, and a retry of an unclaimed
  launch writes both again. **What fixes it is the claim**: a claimed ticket is never re-issued (R4).
  **The record's `job_id` is written once, after the create and before the claim**, so the id cannot
  move it either; a record that names a job and carries no id is a launch that did not finish, and
  the run stops at its claim, which is the safe side (R1).
- **What does NOT change.** No field of the claim names a uid, a claim set or the signer; no field
  the service signs is read from a caller. The record's `job` and `job_id` are read back by this
  service and by the record's own rules, and no other reader outside the binary consumes them —
  they are added to a stored value and neither retyped nor renamed (a field never changes meaning).

## The rule the record's job turns on (D3114)

A record that names a job is a **Batch launch**, and a Batch launch is served only to a VM of that
job — which the account check alone cannot decide, because every Batch job runs as the same job service
account (F4). The field turns on what the record holds **at the claim**: the claim itself can neither
set it nor clear it. The service's rule follows, and it is asked **before anything of the
installation is read** (`credsvc.CheckClaimAttestation`):

- a record that names a job, claimed with **no** attestation, is refused (`ErrClaimAttestation`);
- a record that names a job, claimed with something that is **not shaped like** an identity token
  (three dot-separated base64url segments, `Attestation.WellFormed`) is refused the same way. It is
  a spelling check and not a proof: which VM the token names and which job that VM belongs to are
  the link's;
- a record that names **no** job is a Cloud Run run's: it passes, and the account check is the
  whole of what serves it. The rule is one-directional on purpose — D3114's danger is the
  OMISSION, a claim that leaves the field out and falls back to the account check on a record that
  names a job, and an attestation with no job to bind it to decides nothing either way.

The refusal is the claim route's to serve, with **one audit line** written after the caller is
verified, naming the field and never its content, and the run halts with the claim's own reason
(BR2). The rule function is in this contract so that the route cannot sign without it.

## The registration: the service records the id itself

After the create returns, the launch route writes the job's Google-assigned id on the run's record
(R19; `registerBatch`, `internal/credsvc/launch_batch.go`). There is no registration route and no
request body for it.

- **What the write is held to**: the record must exist, name that job and carry that launch's ticket
  hash, and have no id yet (`RegisterJob`, `internal/credsvc/batchclaim_register.go`).
- **When the id cannot be recorded**, the service withdraws the ticket, then deletes the job, and the
  launch is refused. When that cannot be undone either, the answer is `unknown`; a run with no
  recorded id cannot claim.

## The question the service cannot answer itself: `VMIdentity`

`identitywire.VMIdentity` is the link from a claiming VM to a Batch job (BR3), and it is the whole
of "this VM is this job's":

```go
VMsJob(ctx context.Context, attestation Attestation, job JobName, jobID string, recordedAt time.Time) (bool, error)
```

- It answers **whether the VM that presented the attestation is a VM of `job`**, that the job it
  read carries `jobID`, and that the job is live (exists, has not finished) and was created within
  the bound of `recordedAt`. A VM of another job, a finished job, a job created outside the bound
  and a job whose id is not the registered one are **false, with no error**: those are answers
  about a caller, and the route answers each its own refusal. **A read that failed is the error
  arm**, and an unreadable state is not an answer — a run refused for the wrong reason is a run
  nobody can debug.
- **The link rests on the token's signed claims, and the read of the instance is a cross-check on
  them** (U1, U2, O1, D3101; Check 830, as the owner settled it on 2026-11-29). What says which VM
  is claiming is the identity token's **signed** claims — `instance_id`, `instance_name`,
  `project_id` and `zone` (U2) — and never a field of the instance's own object, which a launcher
  and a hand-made VM can both write: Check 830's `u1-handmade` finding measured a plain Compute
  Engine VM carrying every one of them (`labels.batch-job-uid`, `labels.batch-job-id`,
  `metadata.items.cloudbatch-job-uid`, `name`, `selfLink`, `disks[0].source`). The
  `compute.instances.get` read — of the instance the token names — is a **cross-check** and never
  the anchor: what it reads is held against the claims, so a field a launcher wrote on another
  instance decides nothing. How the claims are held to the job is the link's implementation (BR3),
  and the job's own read is `batch.jobs.get` (D3102 as amended).
- **The bound is stated, once, in this contract**: `ClaimBound` (15 minutes) is the longest the
  service may take between the record's write and the create, and `ClaimClockTolerance` (2 minutes) is
  the slack either side of it — the record's time is this service's clock and the creation time is
  the platform's, and two clocks that agree to the second is a promise neither makes. The window is
  `[recordedAt − tolerance, recordedAt + bound + tolerance]`, and it is narrower than the ticket's
  own life, which is what keeps the ticket from being the bound.
- **The field that holds it is `IdentityConfig.VMIdentity`**, and a **nil** link is an installation
  whose link is not wired: a claim on a record that names a job is then answered the contract's
  `not_served`, because a VM nothing proved is no VM of any job and a claim the service cannot
  judge must not be served on the account check alone (D3114). Nothing falls back.
- It is declared in `internal/identitywire` and not beside the field, because `internal/credsvc`
  already declares a `VMIdentity` of its own — the release wire's struct of the caller's own facts
  — and one name in one package is one thing. The service's field is typed by it.

## The classes, and what each caller is

**The claim's classes do not change** (D3123, R20). The claim is the run's own job service account's
call and nobody else's, whatever launched the run: a run launched by a person, by a roster service
account or by the resident orchestrator claims identically, and the attestation it carries is its
own VM's. The launcher's class is on the issuance record (`Record.Class`) and is never read at the
claim. R20 is the reason it can be: the classes differ in what they may be ISSUED, and not in what
the run they launched must prove.

## The opt-in fact and the deploy input (D3110, D3111, D3112, R17)

A Batch launch is refused where this installation has not opted in, before any job or VM exists. The
launch route reads two facts: the deploy input `FUGARO_BATCH_ON` (`credsvc.BatchEnabledEnv`, on for
`"1"` and off for anything else or nothing), and the published `batch:` block's opt-in, which has
**three states** and not two — absent (nobody opted in), `in`, and `withdrawn` (a written value, so
that an update can tell an installation that opted out from one that never opted in). `fugaro update`
sets the input from the published fact (BR22).

## What each side may rely on

- **The launcher**: it asks the launch route for a run on Batch and names no job, image or account.
- **The run** (BR4): on Batch it claims with its VM's identity token in the full format; on Cloud
  Run it claims with the ticket and the nonce alone, exactly as before. It never names a job at the
  claim, and it never learns anything about the link's answer beyond served or refused.
- **The service**: its launch route writes the record with the job's name, creates the job and records
  its id. It reads the record's job to decide whether a claim needs an attestation, and it asks the
  link before signing. It stores no attestation and no ticket.
- **The link** (BR3): it is asked one question about one VM and one job, it answers false for every
  VM that is not that job's, and it answers an error only when the read failed. It is told the
  bound and the tolerance, and it is told what it rests on: the identity token's signed claims,
  with the read of the instance as their cross-check (the link's own section above, D3101).
