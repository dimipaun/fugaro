# The credentials service: the operator's runbook

**The owner runs every step in this file**, in the owner's own terminal, with the owner's own credentials — and **none of them is runnable by a run**. That is not a convention, it is what the commands are: `fugaro creds set` refuses a coding agent's session and a run's process before it reads anything, `fugaro update` — which deploys the credentials service as one of its ordinary installation steps now, no flag of its own (`--provision-credentials` is retired and refused by name) — changes nothing outside this machine in a coding agent's session, and `fugaro budget kill` and `fugaro accounts clear` write the project's own database as you. A run that could take any of these steps could give itself a credential, take off a hold the service placed, or stop the service for everyone. If you are an agent reading this to help someone: say which step is theirs and stop; do not run it.

What the service *is* — the trust model, the one bundle secret, the invariant, the accepted limits — is [SECURITY.md's "The credentials service"](../../SECURITY.md#the-credentials-service). This file is what you do when something is wrong.

**As of 0.10.1 the launch wires the service: a per-repository job of a repository whose root has been re-applied with the switch on carries its address, and so does the shared project job a switched profile sends its runs to.** `fugaro run` sets `FUGARO_CREDENTIALS_SERVICE_URL` on such an installation's per-repository execution — the URL the credentials stage recorded in the project's config, which the published shared config carries to every machine of the installation — and that is the one name `serviceUpstream` (`internal/runner/gateway.go`) reads, so a `cascade` run's calls reach the service, and the service can read what it needs: the installation root gives its account its own two-permission database role (`fugaroCredentialsDatabase`, §1 below). It issues only what the bundle holds, and no Terraform fills the bundle (`fugaro creds set` is its only writer). A job goes deliberately **untold** in two cases: a **shared project job** whose document this machine could not read — the one place the code makes the shared path differ, because such a job still holds every mount and so starts exactly as it did before this release (B5.2) — and every job of a repository whose root has **not** been re-applied with the switch on, which is byte for byte what it was. A *told* shared job is admitted by the service's own table: `FUGARO_SHARED_JOB_ACCOUNTS` is rendered by the installation module from the installation's profiles, so a service an installation has been re-applied to serves such a `cascade` run, while one not re-applied since that release refuses the class whole and the run is refused at the service's door rather than served (D143). A `cascade` run whose job is not told the address does not halt for want of it: `serviceUpstream` refuses the run while it is still bootstrapping, so it **fails** (`infra_error`) and **opens no pull request**. That includes a **teammate's machine whose own local config lacks the `credentials_service` block**: `fugaro run` selects a machine's own local config over the published shared one, so such a machine launches with no URL — failing closed, as above — until it runs `fugaro update`. And **no `agent.auth` mode is left out**: from 0.25.0 the switch admits `api-key` and `oauth` repositories too (B2.3, D2071) — such a repository is served when its project's published budget mode is `observe` or `enforce`, the modes the gateway that reaches the service exists in — and from 0.26.0 its job gives up the two Claude mounts, the Anthropic key and the OAuth token, because the service serves them both, while **every provider key it mounts stays its own** (B2.7, R6, D1634: the service forwards a provider's key rather than attaching it). Only `vertex` is never admitted: its calls go to Vertex AI on the job's own service account, so it keeps every mount. A repository the switch holds off — a `vertex` one, one whose root was applied with the switch off, a mode-off project — keeps every mount and is handed no address. Every step below is the shape of the outage for the wired service — and §1 is still the first thing to read, because it is also how you see that the service is deployed.

## 1. Is the service on at all?

```bash
fugaro creds ls
```

`fugaro creds ls` is the one Fugaro command that answers part of this. It reads the bundle container the service issues from, and it needs the container to exist and to hold a version the service's own loader could read — so an installation that has not run `fugaro update` since the release that deploys the service has no container at all — the installation root's own apply is what creates it, on every installation, and no other command does — and the command says so as a named failure rather than as an empty list (an empty answer would read as "the bundle holds no credential" while the service is in fact issuing from one this command could not read). Its rows are the credential **names** and their metadata, never a value.

**What no Fugaro command answers is whether the Cloud Run service itself is deployed**, and `fugaro doctor` is not the exception: its three credentials checks are about the credential marks (`creds-broken`, `creds-unknown-state`) and the deployed rules' marker (`creds-rules`, silent unless the cascade is switched on), and they name no piece of the service. The reads that do answer it are `gcloud` ones, and they are here — the service, its own account, and the one grant:

```bash
gcloud run services describe fugaro-credentials --project <gcp-project> --region <region>
gcloud secrets get-iam-policy <bundle-container> --project <gcp-project>
gcloud run services get-iam-policy fugaro-credentials --project <gcp-project> --region <region>
```

- **The service** is the first read: a service that was never applied answers `NotFound`, and the one that was names its revision, its own account (`fugaro-credentials@<gcp-project>.iam.gserviceaccount.com`) and the image it runs pinned by digest.
- **The service's account and its two grants** is the second: the bundle container's policy holds exactly **one** member — that account, on `roles/secretmanager.secretAccessor` and nothing else (Q6) — and the same read over any model secret of the project shows no member for it at all. Its second grant is its own database role, `fugaroCredentialsDatabase`, and the read that shows it is the Firebase project's policy, not the secret's: `gcloud projects get-iam-policy <firebase-project> --flatten="bindings[].members" --filter="bindings.role:fugaroCredentialsDatabase" --format='table(bindings.members)'` prints **one** member, `serviceAccount:fugaro-credentials@<gcp-project>.iam.gserviceaccount.com`, and **no condition** on the binding. The role holds exactly `firebasedatabase.instances.get` and `firebasedatabase.instances.update` — the database's two data permissions, the narrowest reach that lets the service read a run's outcome node (the first database read of a call, in the identity check), the stop switches, the policy and the `creds/` state and write the `creds/` nodes it owns — and no instance lifecycle permission (`create`, `delete`, `disable`, `reenable`, `undelete`): `gcloud iam roles describe fugaroCredentialsDatabase --project <firebase-project>` is how to read the list back, and a permission beyond the two is a finding, not a repair. The container's ID is the one `fugaro creds ls` prints and the refusals in §3 name; an installation whose deployment predates 0.10.1 has no such binding at all, and that is the shape of "the service cannot read the database yet" (§3, step 2).
- **The job side** is the third: one `roles/run.invoker` member per repository job account, written by each repository's own `fugaro update --repo` after the opt-in, and never `allUsers` or `allAuthenticatedUsers`.

The live checklist's **Check 94** (Task C1.23) is the register's version of these three reads, and it is **written in [docs/gcp-live-checklist.md](../gcp-live-checklist.md)** — its `## Check 94` section carries the same `gcloud` reads of the service, its account's two grants and the job side, and it is **NOT RUN** — so run it there when you want the register's record; the three reads above are the quick form of it. §10 is the same check's audit-log half, which is also yours to run.

A repository whose root has not been re-applied with the switch on is not silent either — but the refusal an operator meets there is the **switch**'s, not this service's. The launch gate reads the project's published policy, the gateway's mode and the rules marker, and never this service or its bundle: so a policy that carries no `routing.claude: {via: cascade}` refuses the run at launch, before any model call, while a policy that carries the switch launches the run, and the run then **fails at bootstrap**: `serviceUpstream` (`internal/runner/gateway.go`) refuses a `cascade` run whose job carries no `FUGARO_CREDENTIALS_SERVICE_URL`, and that is exactly the case of a job this release does not tell — a repository whose root has not been re-applied with the switch on, or a shared project job. That is a **failed run, not a halt** — `infra_error`, and **no pull request is opened**, where a halt would have left a draft. What makes a `cascade` launch legal is the switch, not the service.

## 2. A run halted: read the reason before anything else

A run that halted for this service exits 0 and leaves a **draft** pull request whose report starts `Halted: <reason>`. `fugaro runs ls` shows the same reason, and `fugaro diagnose <run> --json` carries it with the halt's detail and the log tail.

| Reason | What happened | What you do |
|---|---|---|
| `no_credential` | The service answered that no credential was usable — every tier is exhausted, broken or held — or it kept answering that way through the runner's bounded waits. | §4 |
| `creds_rules_denied` | The database's deployed rules predate the cascade's fields, so the run's own credential state cannot be written at all. | §5 |
| `budget_unavailable` | The budget backend was unreachable for three minutes — **or a refusal of this service stopped the run**, which the gateway halts with this same reason and the refusal's class in the halt's detail (D143): `fugaro diagnose <run> --json` says which of the two it was. Nothing about the work was decided either way. | §3 where the detail names a class; otherwise wait until the backend is back, then `fugaro run --pr N`. |
| `kill_switch` | Someone stopped the project or the repository on purpose. | §7 — do **not** follow up until you mean to. |

A `cascade` run whose job has no service address is not in this table at all: it never halts. It fails at bootstrap (`infra_error`, no pull request) — §1.

## 3. The service is down, or refuses everything

A `cascade` run has **no credential of its own to fall back to** — that is the design (D143), not a bug — so a wired service that is unreachable halts the run named rather than reaching for an in-job key. (A job with no service address at all does not get that far: it fails at bootstrap, §1.) What to check, in order:

```bash
fugaro budget show            # the mode, the caps and the kill switches
fugaro accounts ls --repo <owner/name> --json
fugaro creds ls
```

1. **The kill switch.** `fugaro budget show` says who set it, when and why. If it was deliberate, stop here.
2. **The service itself.** Read the service's own state before you act on it — **zero instances is not a fault**: Cloud Run scales it to zero between reviews, the first call after idle pays about a second of cold start and is served, and the installation's module sets no minimum instance count ([spec.md](spec.md) states the design). The shapes that do answer nothing are §1's own reads failing: a service **never applied** (`NotFound`), a revision that **fails to start** (the `gcloud run services describe` status names it, and the image is what to re-deploy), and a caller **IAM refuses** (`PermissionDenied` — the repository job's `run.invoker` member, §1's third read). Re-deploy the released image for a revision that will not start; fix the invoker grant for a caller that is not allowed to reach it.
3. **The service's own line.** Once you know the service is up and still refused — `state_unavailable`, `no_candidate_credentials` or `exhausted_until` on a call a run made — the cause is in the service's **own** log and nowhere else: the sentence a run halts on is the refusal's *class*, and the gateway reduces it to one line for the agent, so which of the service's reads failed is not in the run's record at all. Every refusal of a model call whose run identity the service has **verified** writes one WARN line beside the act's audit line: `credsvc: refused`, carrying the refusal's `type` and `status`, the `repository` and `run` it was about, and the fields to read — **`read`**, which names the read that failed: `kills` (the stop switches could not be read), `policy_shared` (the project's published node), `policy_prices` (the shared node's model prices, read into the table the request's own check bounds a call by), `slip_read` (the record a slip-carrying call is admitted by), `bundle`, `selector_marks`, `selector_leases`, `selector_current` (the cascade's own three reads of the shared state, each its own node), `state_write` (the state it *writes* instead: the mark a 401 or a usage limit leaves, the run's placement and the round-robin counter), `secret_read` (a per-secret container) or `upstream_send` — and **`error_class`**, the Go type of the error underneath, and **`tried`**, the credentials a selection considered with the reason each was not used (the paragraph below reads it in full). The line is not the model call's alone: the GitHub App mint, the sign, the review pairing and the Bitbucket proxy answer through the same refusal path and write the same line (the Bitbucket route writes a `credsvc: a Bitbucket call was refused` line of its own beside it, and that one is where the route's `purpose` and `class` are). So a `credsvc: refused` line for a run is **not** proof that a model call was refused: the line carries no route and no purpose field, and its `type`, `status` and `message` are what name the refusal.

   **`tried`** is the one field that names credentials, and what it names are the bundle's own keys — `belong (not_admitted)` — never a value, a token or a key: it is the reason beside each name that matters, because that reason is the filter that removed that credential, and it is empty where the refusal had no selection behind it (the mint, the pairing, the request check).

   A refusal of a model call taken **before** the run's identity is verified is the exception, and the one shape that writes **no line at all** — neither this one nor the audit line it would sit beside, because there is no verified run to name: the state the identity is checked against could not be read, the run has already ended, or the job is not one this service admits. So `state_unavailable` on a model call with **no `credsvc: refused` line for that run** is this shape and not a refusal that failed on nothing: §1 is where its cause is read (the service cannot read the database yet).

   An empty `read` does **not** mean no read failed — it means the line has no read to name, and what tells an operator which refusal it was is the `type`, the `message` and the `error_class` beside it, never a label. Read it that way in every case, including the first below, where a read did fail. Three shapes have it, and the `type` is what tells the third's two cases apart:

   * **`error_class` empty too — the refusal was taken on nothing this line labels.** The refusal is a decision or a step, and only one of these is a failure: the **candidate list's own build** refused the call, and there a read *did* fail — the list is a step and not one read of one node (the crafts narrow it where the installation publishes them, and the admissions fill it), so there is no one read to name and its `message` is what names the read that failed (`the repository's admissions could not be read`, or the crafts' sentence naming the node it was built from): **that sentence is the read**, and the empty `read` says only that the line could not name it. The rest are refusals nothing failed on: the stop switch is ON, the call's own body or headers are ones this service does not read, the request is one the project's own rules refuse, the project's **policy node is not published** (its sentence is the one a failed read of it leaves too, and it is the empty class that says the node was simply not there: a failing read writes `read=policy_shared` and a class of its own), or a step of the route (the pairing, the mint, the sign, the proxy) is refused.
   * **`error_class` `*creds.ExhaustedUntil` — the wait** (`exhausted_until`, the commonest refusal here): every credential the call may use is held or lapsed, and the message carries the reset the call must wait for.
   * **`error_class` `*errors.errorString` — a selection that found nothing usable**: the message is this service's own sentence, and the `type` beside it says which of the two it is. **`no_candidate_credentials`** is the one that names a *configuration*: the list the selection was given was empty, and the state was read — the sentence says so, and `tried` names every credential this call considered with the one reason each was dropped — and that reason is the filter that removed it. The filters are the project's published policy and the repository's own configuration, in this order: the repository's node's `credentials.accounts`, each account's `allow_repos` on the shared node, the project's own `allow_repos`, the repository's `claude_accounts` (with its `allow_data_to`), and the crafts and the slip fence where they apply — so a `tried` naming the accounts with `not_admitted` is an admission to fix in those documents and never a database to look at. An **empty** `tried` beside it is not a filter at all: the installation's bundle holds no model credential, which `fugaro creds ls` and step 4 below answer. The other one is **`state_unavailable`**, where the sentence names the selection's own failure (no credential the call may use, a fallback the policy forbids). Read `fugaro diagnose <run> --json` for the same refusal's halt detail, which names the reasons the credentials were dropped.

   The line never carries the error's text, because a database error embeds the path it read, and never a credential. Read them for one run:
   ```bash
   gcloud logging read 'resource.labels.service_name="fugaro-credentials" AND jsonPayload.run="<run id>"' --freshness=1d --format=json
   ```
4. **The bundle.** `fugaro creds ls` answers a **named failure** for every way the bundle can be missing, and **never an empty list**: a document this command can list always holds at least one credential, because the loader refuses an empty one. Read the failure it names — each is a different repair:

   | `fugaro creds ls` says | What it means | What you do |
   |---|---|---|
   | `the credentials service's bundle container <id> is not in project <gcp-project>` | No container: this installation has not run `fugaro update` since the release that deploys the service (the installation root's own apply creates the container, and nothing else does). | Run `fugaro update` — it deploys the service on every installation and creates the container — then `fugaro creds set NAME`. |
   | `the bundle container <id> holds no version: no credential has been set yet` | The container is there and the owner has never written a document. Fine in Terraform, and the service fails closed on it with a named refusal of its own. | `fugaro creds set NAME` writes the first document. |
   | `nothing was read: the newest version of the bundle container <id> is DISABLED` | The document is there and Secret Manager will not serve it. Not "no credential", and this command will not guess at it (a write on top of a document it could not read would drop every credential in it). | Enable the version again (`gcloud secrets versions enable <version> --secret=<id>`), or set a credential once it is enabled. |
   | `the bundle in <id> is not a document the credentials service accepts: <class>` | The loader refused the document — the same loader the service reads it with, so the service is refusing the same document. | Fix the document with `fugaro creds set NAME`; the class names what is wrong. (The sentence begins `nothing was written` here too: one message serves both commands.) |
   | `this identity may not read the bundle container <id> in project <gcp-project>` | The read is the owner's own project IAM — `secretmanager.versions.get`, and Project Owner or Editor carries it. | Run it as an operator; nothing was read. |

   Two failures the table does not cover, because neither is about the bundle: the command is refused outright in a coding agent's session (the header), and any answer of the project's API that the command does not recognise comes back as the server's own text, bounded to one printable field — a read that failed for a reason of its own, not a bundle state.
5. **The rules marker.** `creds_rules_denied` is a *deployed rules* problem, not a service problem: see §5.

## 4. A run halted for a missing credential

The service answers with a typed refusal naming the reset time when an account is exhausted, and the runner **waits** for that reset inside the job's own timeout, resuming the stage it was in (D138). A halt means the waits ran out — or the service kept naming a reset that had already passed — so the credential really is unusable now.

1. **See the states.** `fugaro accounts ls --repo <owner/name> --json` prints each admitted account and its state: free, exhausted (with its reset), broken (a 401 — nothing clears it on its own) or backed off. Read `complete` first: when it is `false`, project selection failed on this machine and the list may be short of the repository's real accounts, so say that rather than concluding there is nothing to switch to.
2. **Wait, or replace.** An exhausted account needs its reset time to pass, or a different token under the same name. A broken account needs its token replaced — that is `fugaro creds set claude-oauth-token-<account>` (or `fugaro creds set claude-oauth-token` for the default account), which reads the value from stdin or a hidden prompt and never from an argument.
3. **Clear the mark** for a replaced token: §5. A **backed-off** mark is refused by `fugaro accounts clear` on purpose — a probe is what clears it, and clearing it by hand would route real work to a credential that has not answered since it was held.
4. **Continue the run.** `fugaro run --pr N` on the draft pull request the halt left, once a credential is usable again. A run that halted *before* pushing anything has no pull request: start it again.

Nothing here is a switch of account: the cascade picks the credential, and the account a run used is not the local config's to choose. The account switch in [the working skill's diagnose reference](../../plugin/skills/working/reference/diagnose.md) §5 is for an `oauth` workflow's personal subscription and does not apply to a `cascade` run.

## 5. A wrong mark: clearing an exhausted or broken credential

```bash
fugaro accounts clear NAME            # the typed confirmation is answered at your own real terminal
fugaro update --firebase-project <gcp-project-id>   # only for creds_rules_denied
```

`fugaro accounts clear NAME` is the only thing that ends a `broken` mark, and it also clears `exhausted`. It writes one node — `creds/marks/NAME` — conditionally on the value it read, so a mark the service changed while you were reading is not lost. Replace the token **first**: the service marks it broken again if the token is still refused.

`creds_rules_denied` is the other kind of wrong state, and it is not a mark: the database's deployed rules predate the fields the cascade writes, so the run cannot record its own credential state. The remedy is the owner-run `fugaro update --firebase-project <gcp-project-id>` with a current release, which deploys the rules the cascade's fields need; the halt's own report names that command. Until it runs, every `cascade` run halts there.

## 6. Rotating the bundle

```bash
fugaro creds ls                       # the names, never a value
fugaro creds set NAME < token-file    # read-modify-write, then the old version is disabled
```

The bundle is **one** Secret Manager secret holding every credential the service can issue (Q6), so a rotation is a read-modify-write of one document: the other entries keep their bytes, the whole document is parsed with the service's own loader before it is written, and the version it replaced is **disabled** afterwards — a superseded bundle that stayed enabled keeps every rotated-away credential readable, which is the one thing a rotation is for. Terraform manages no version and cannot do that, so the command that writes does.

**What a rotation does to a run in flight:**

- **the call already in flight keeps the credential it was given** — the service attached it before the rotation, and the rotation does not reach into a call already being proxied;
- **the next read of the bundle** serves everything after it, so a run that has not called yet gets the new credential at its next call, and the bundle's short cache bounds how long "the next read" is;
- a run **mid-way through** a credential a rotation *removes* is the wait-or-switch path (§4): the service answers its typed refusal, and the runner waits for the reset or the run halts named. Rotate a name away only when you mean to end the runs using it.

## 7. Stopping the service issuing, in one command

```bash
fugaro budget kill --all                  # the whole project
fugaro budget kill --repo <owner/name>    # one repository
fugaro budget resume                      # --all or --repo, to clear it
```

The service reads the same kill switch the rest of Fugaro does, **before it reads the bundle**: a stopped service reads no credential at all and answers a typed refusal that halts the run. This is the one-command "stop issuing" — it needs no service deploy, and it reaches runs already in flight (they halt within seconds, except a run in its last stage, which finishes pushing its work first). An unreadable switch is a refusal, never an off switch, so a database outage stops issuance rather than opening it.

This is also the switch that a wrong credential or a runaway tier A is answered with: stop issuance first, then work out which credential was wrong. `fugaro budget show` names who set the switch, when and why.

## 8. Taking a `credentials` member off a published node

**No CLI writes or removes a `credentials` member in this release**, and `fugaro validate` cannot remove it either: it reads the published node and reports. The refusal names both ways out, and they are:

1. **Edit the node by hand** — remove the `credentials` member from the published policy document in the database, leaving everything else as it is; or
2. **publish a fresh policy** — `fugaro project policy publish --delete` drops the published policy entirely, and the next ordinary publish writes one without the member.

Take the second only if dropping the policy is what you mean: with the policy gone, project-centric mode is off for the project until a publish puts it back. Editing the node is the narrower fix.

## 9. Turning the service off

**An ordinary `fugaro update` puts the service back.** The deployment is no longer an opt-in: that command's own installation stage writes `credentials_service` into the installation root's tfvars on every installation, so a block removed by hand returns on the next `fugaro update`, and keeping the service off is a state you hold by not running it — not one the CLI keeps for you. The switch an owner does control is the per-repository one: a repository's root re-applied with the service off (its `fugaro.yaml`'s `agent.auth` moved off the cascade, which is what the spec reads) keeps its jobs, mounts and grants exactly as they are.

This is an **ordered** procedure — re-apply every repository root first, then forget the container, then take the block out and apply — and the order is the part that is easy to get wrong. The bundle container carries `prevent_destroy`, so a plan that drops the opt-in fails whole (`Instance cannot be destroyed`) and applies **nothing** — the service, its account and the grant cannot be removed in that plan either. That is deliberate: it is what keeps a plan from deleting every credential at once.

1. **Re-apply every repository root, first.** In each repository's checkout:

   ```bash
   fugaro update --repo
   ```

   The `run.invoker` grants on the service and the model-secret accessors the service displaced live in the **repository** roots, not in the installation. A repository root that is not re-applied keeps declaring a service that step 3 is about to remove, and its own apply then plans an invoker grant on a resource that no longer exists — its apply fails there instead of finishing the opt-out. Do this for every enrolled repository, before the two steps below.

2. **Forget the container** (this deletes nothing in GCP, and leaves every credential in it alone):

   ```bash
   terraform state rm 'module.installation.google_secret_manager_secret.credentials_bundle[0]'
   ```

   The address is the installation **root's** state: the resource is inside `module "installation"`, so the module prefix is required — the bare address names nothing in that state and `terraform state rm` refuses it. The single quotes are required too: `[0]` is a glob to zsh, which would refuse the command before Terraform ran.

3. **Take the block out and apply.** With `credentials_service` unset, an ordinary plan and apply removes the service, its account and the grant, and touches no secret (an ordinary `fugaro update` afterwards writes it back — see the paragraph above):

   ```bash
   terraform plan
   terraform apply
   ```

**The bundle container and its document are left behind by all three steps**, with every credential still in it — that is what step 2 buys. Delete the container yourself, by hand, when you are sure nothing needs it. Rotate or revoke the credentials in it at the providers as well: deleting the container does not un-issue a token that has already leaked.

## 10. The audit log: the `DATA_READ` step a live check needs

This is the step **Check 94** (Task C1.23) reads back, and it is here because the check cannot do it for itself and no Fugaro command does it either.

Secret Manager `DATA_READ` audit logs are **off by default**, and Fugaro's Terraform manages no audit config, so the live check reads the config back before it reads a log line. Turn them on yourself, the same owner-run way [bucket-iam/spec.md](../bucket-iam/spec.md)'s H13 records for the runs bucket's `DATA_WRITE`:

```bash
gcloud projects get-iam-policy <gcp-project> --format=json > policy.json
# add an auditConfigs entry for secretmanager.googleapis.com with a DATA_READ log type
gcloud projects set-iam-policy <gcp-project> policy.json
```

Then read the log back: a bundle read is **one** entry, naming the secret and never a value. With one bundle secret (Q6) the log shows that the service read *the* secret; it does not show which credential inside it was used.

## 11. The Bitbucket proxy: rotating its tokens, and what an outage looks like

The service's **git half** is the Bitbucket proxy: on a repository whose installation opted in **and** whose published node's `bitbucket_token` block admits it with `proxy: true`, the run's git traffic reaches Bitbucket through the service and the run's own git environment carries no token at all (SECURITY.md's "The Bitbucket git proxy"). Two operator facts differ from the model half above.

**The service moves first: `fugaro update`, then the write, then `fugaro update` again.** The proxy accepts any mix of the three token types — repository, project and workspace — and several at once, each stored under its own name — and the coverage of each reaches a run only once the policy is published, which is the second bullet below — `fugaro creds set bitbucket-token--<name>` asks for the type, the coverage and an optional expiry, checks the token against Bitbucket, and writes nothing at all when the check fails. Because the token is chosen per request, one run can carry **more than one Bitbucket identity**, one per token that acted (D472) — so the pull requests and comments of a single run can be attributed to two accounts, and the audit line's `credential` is what says which token made one. Two facts fix the order around it:

- **a deployed service older than the release that knows the family refuses the whole bundle.** The family is a set of bundle keys, and the loader refuses a document carrying a key it does not know **whole** — every credential in it, the model credentials included — so a service still rolled back turns every model call and every GitHub mint of the installation into a refusal the moment such a key is written. `fugaro creds set bitbucket-token--<name>` refuses that write itself where the deployed service is too old to read it, which is the guard and not the whole of the care: **run `fugaro update` before the write**;
- **nothing of the token reaches a run until the policy is published.** The coverage lives in the published node, so the third step of the order is **`fugaro update` again** after storing one, exactly as the mounted path in [docs/git-providers.md](../git-providers.md) asks. That update's policy stage is the publisher — the plan's own task T12 (`docs/bitbucket-token-types/implementation-plan.md`): `projectpolicy.DeriveBitbucketTokens` derives the node's `bitbucket_tokens` key from each record of your local project config's typed tokens and from the identity and verification time the creds state store holds for it (R5, R12), and the stage writes the key into `config/policy/shared`. A typed token stored **between** the two updates is in the bundle and in your local config and **serves no request** until the second one (the proxy skips a bundle key the node has no record for, which is the fail-closed direction), and the legacy `bitbucket-token` above goes on serving exactly as it does now. A project that records no typed token derives no key at all, so an installation holding the legacy entry alone converges with no step and no read of the store (R3). What that publish does to a run already going is `docs/design/update-in-flight.md:62`: a **proxied** call re-reads the node on every request it serves, so the call after the publish may be served by a different token than the call before it, no run is asked to finish first and nothing of one is rewritten. Before that update, **upgrade the CLI** — a CLI of the release behind refuses a node carrying the top-level key and cannot launch against the project until it is upgraded. That step is the `For operators` line of the release that carries the publisher (`docs/releases/v0.26.0.md`); the rule is v0.25.0's, recorded under that release's `Known limits` heading (`docs/releases/v0.25.0.md`), because v0.25.0's own `fugaro update` cannot publish the key.

**When a token fails, it is marked, and the next request uses the narrowest token that still works.** A 401 that a read of a repository the token covers confirms marks **that one token** `broken`; a 429 marks it `exhausted` until `Retry-After`; a 403 or a 404 marks nothing. The mark is per token, under the document key it was stored with, in the `creds/tokens/<name>` subtree — a **different node from the model half's** `creds/marks/<name>`, so `fugaro accounts clear` clears a model credential and never a Bitbucket token, and a token named `ci` is never read as the account `ci`. A call whose repository a wider token also covers keeps working and is served by that wider token, which is what the audit line shows: `credential` names the token that served the call and `status` carries the reaction it took (`broken` or `exhausted`) where it closed one. One shape to know before you go looking for a command: **a token a 401 marked broken stays out of service, and no Fugaro command clears a Bitbucket token's mark in this release** — `fugaro accounts clear` writes the model half's node and never this one, and `fugaro creds set` writes an added token's identity and verification time and never its state. So a token stored under a name that is already marked broken is a token that name still refuses, and there are two ways out: **store the replacement under a name of its own** (the mark is keyed by the token's name, and a token the node carries under another name serves what the broken one covered), or **clear the node by hand** — remove `creds/tokens/<name>` from the database, which takes the token's hold with it and touches neither the bundle entry nor your local config's record. That node is also where the token's **Identity** (the account UUID the add-time check proved) and **VerifiedAt** live, so removing it drops those two as well; running `fugaro creds set bitbucket-token--<name>` again on that token records them again — and it re-checks the token against Bitbucket on the way in, which is what the next `fugaro update` reads the store for when it publishes the token's coverage and identity into the node (R5, R12). Read the class the refusal named (`token_broken`, `token_throttled`) and the audit line's `credential` before either, because a token that is merely throttled comes back by itself and one that is broken does not.

**A rotation writes one copy per credential the proxy and a build both hold, while S4 is open.** A **typed** token (`bitbucket-token--<name>`) is the **proxy's alone**: rotating it is one write of its own bundle entry, and every build goes on cloning with the repository's own `bitbucket-token` (or the project copy) exactly as before — unless you stored the same token there too, in which case that copy is the second write. The **legacy** `bitbucket-token` entry is both: the proxy's copy, and, through the repository's own `bitbucket-token` secret, the build account's, so rotating it is two writes of one new value and a rotation that misses the second leaves every build of the repository cloning with the token you just revoked:

```bash
fugaro creds ls                                                        # the names, never a value
fugaro creds set bitbucket-token < token-file                          # the proxy's copy, in the bundle
fugaro secrets set bitbucket-token --repo <owner/name> < token-file    # the build's copy, until S4
```

The bundle write is §6's read-modify-write, and the version it replaced is disabled afterwards. The repository's own copy is the ordinary one, or the project-wide one where the token really is one workspace token. Wait for the builds and executions using it to end, then revoke the old token at Bitbucket. The two copies must not disagree: the build and the proxy would authenticate with different tokens, and one of them is the one you meant to retire. A repository the node does not proxy has one copy only, the one it has always had.

**The copy a build reads is the service's only once its step is handed the service's address, and no build of this tree is.** Both halves of the fetch are in place (B4.5): `fugaro image git-credential` asks the service's build route whenever its environment names the service, and the request builder writes the address the step reads into the build's substitutions — but **nothing hands a repository's build request or its check job that address on this tree**, so a switched repository's build and its daily image check still clone with the repository's own `bitbucket-token` secret, and **while S4 is open the two writes above are the operator's for every repository**, switched or not. The build account still holds `secretAccessor` on that container and the build request still resolves it into the credential step's environment, so a rotation that skips the second leaves the token you retired in a container that account can read; that copy and the accessor are what S4's own flip (B4.9) ends, beside the wiring that hands a build the address and so stops the clone reading it. From the release carrying both, a rotation of the legacy entry on a switched repository is the **one** bundle write above and the `fugaro secrets set` line is not owed there.

**A cold start and an outage land on the clone.** The service scales to zero (§3's second read), so for a proxied run the first git request after an idle period, the clone, pays the cold start before any work. It is one revision with **no redundancy** beyond Cloud Run's own, so a service that is never applied, a revision that fails to start and a caller IAM refuses leave every proxied run unable to clone — and §3's reads are what tells those apart. A proxied run that cannot reach the service fails or halts named and **never falls back to a token of its own** (D143): it has none to fall back to, which is the point. Every Bitbucket repository the node does not proxy is untouched by all of this: its runs mount and read their own token exactly as before.

## 12. The Bitbucket read consumer: creating it, and stopping, rotating and transferring it

§11 is the **proxy's** token — the one a run's git traffic reaches through the service. This section is the other Bitbucket credential the bundle holds: the **read consumer**, a read-scoped Bitbucket Cloud OAuth consumer stored as the bundle's `bitbucket-read-consumer` entry (D361, D362; `internal/credsvc/bundle.go`'s `BitbucketReadConsumerSecret` and `KindBitbucketReadConsumer`, read by that file's `Bundle.BitbucketReadConsumer`). The service's **read mint** is what spends it and the only thing that does: `POST /v1/bitbucket/read-token` — `internal/credsvc/bitbucket.go`'s `BitbucketReadPath`, served by `Server.bitbucketRead` — and it hands the token to a **person** or to the **coordinator job**, and to no run. A caller presenting a run identity on that route is refused by name, and a refusal there is audited like every other mint (§7's stop switch is read first, so a stopped service reads no consumer at all).

**It is the installing person's consumer, and that is both its point and its limit (D367).** Create it under the **installing person's own account** at Bitbucket, with **read scopes only**. Every token it mints then acts as **that person**, read-only: the reads it makes are their reads, and it **stops working when that person leaves the workspace or loses access** — which is why §6's rotation is not the whole of keeping it alive, and why the ownership transfer below is a step of its own. Nothing here narrows what the token reaches: the mint picks **who receives a token**, never what the token can read (G11).

**One fact about creating a consumer is UNVERIFIED, because Check 145 has not been run.** Bitbucket Cloud's own pages disagree with each other and with the token endpoint, and the reconciliation carries it as open rather than as a reading:

- **U14** — whether creating an OAuth consumer needs **workspace-admin rights**, and whether the token then reaches admin endpoints beyond its scopes. If it does, the person who creates this consumer has to be an admin, and the scope allowlist below is the only thing holding the token's reach.

**U14 is UNVERIFIED**, and `scripts/live-checks/check145.sh` is the owner-run check that settles it; it also records the token's lifetime (U1), its reach (U3), the plan the sandbox admits (U4), the seat count (U5), IP allowlisting (U8), the grant's scope listing (U11) and whether repeated grants are distinct (U12). Until it has run on a sandbox workspace, treat the clause above as unanswered rather than as either answer.

**U15** — whether the consumer must be marked **private** — **is closed (2026-11-10)**, and it needs no step here: Check 145 ran, the create form offers no such choice, and the grant worked for the consumer it made ([bitbucket-credentials/reconciliation.md](../bitbucket-credentials/reconciliation.md), its "U15 (closed 2026-11-10)"), so there is nothing for this section to tell an operator to set.

**Write it with `fugaro creds set`, and write it only after `fugaro update`.** The value is a YAML mapping of exactly `key`, `secret` and `workspace`, one field per line (`internal/cli/creds.go`'s `readConsumerShape`, read by `readConsumerNode`); the `workspace` is the workspace the installation's repositories are in, and the read mint refuses a repository whose workspace is not that one, by name (G11):

```bash
fugaro creds ls                                     # the names, never a value
fugaro creds set bitbucket-read-consumer < <consumer-file>
```

The value comes in on **stdin only** and is never an argument, and the command is refused from a coding agent's session and from a run's process before it reads anything (the header). **Run `fugaro update` first, on every machine that writes:** the deployed service has to be a version that knows the entry's kind, because the bundle loader refuses the **whole** bundle on a key it does not know — writing this entry into a bundle an older service still reads halts every model call and every GitHub mint of the installation. And **never write a `bitbucket-run-consumer` entry by hand**: that kind is unknown until the parked run-mint slice returns, the loader refuses the whole bundle on it, and the writes above are the only ones that check what they write.

**Who the consumer is minted to, one caller class per command (B1, B2, B5).** The read mint admits exactly two classes, and which one a call arrives as is decided by the verified email of the Google ID token it presents (`internal/credsvc/auth.go`'s `VerifyReadCaller` and `readCallerClass`; the people are the installation's operators, the `PersonAccounts` that file's `Authenticator` is built from):

- the **person class** — a person, for `coordinator show` on a Bitbucket repository and for that person's **own local** `coordinator status --repo <owner/name>`. The person's own Application Default Credentials are enough — `fugaro` mints the token from them, and `fugaro update` deploys the service that admits the audience that token carries: that class admits the ADC audience and gcloud's own audience beside the service's own URL;
- the **coordinator class** — **the coordinator account alone**, for the sweep the coordinator job runs. Every other account is refused by name, including the coordinator's planned resident service, and that class admits the service's URL as the token's audience and nothing else.

**Nothing a person runs goes through the coordinator class, and nothing the coordinator runs goes through the person class.** The consumer itself is the same entry for both, and a class admits only while the bundle holds one.

**The stop switch: take the consumer out of the bundle.** A bundle with no read consumer is a read mint that is refused with `state_unavailable` and *"the credentials bundle holds no Bitbucket read consumer"* — a refusal and **never a fallback to another entry**, so the model cascade and the proxy carry on untouched while every read of a Bitbucket repository through the service stops. Read the **sentence**, not only the status: `state_unavailable` is what the service answers for the states it cannot serve — the stop switches it cannot read, the kill switch, a bundle that fails to load, a failed Bitbucket exchange, a token carrying a scope this route will not hand on, a failed audit, and an answer it could not build, among others — and the message is the only thing that says which one you are looking at. The list is an example rather than the whole of it: nothing about the status and the error type tells this refusal from any other, so read the text. **No Fugaro command removes an entry from the bundle**: `fugaro creds set` writes one name and is a read-modify-write, and it writes nothing else, so this one step is a hand write of a new bundle version that omits the entry — and **the version it replaced has to be disabled by hand too**, because the command that normally does that is the one you are not using, and a superseded version that stays enabled keeps the consumer readable, which is the one thing removing it is for:

```bash
fugaro creds ls                                                          # the entry is there before you start
gcloud secrets versions access latest --secret=<bundle-container> --project <gcp-project> > <bundle-file>
# edit <bundle-file>: delete the bitbucket-read-consumer block and change nothing else
gcloud secrets versions add <bundle-container> --project <gcp-project> --data-file=<bundle-file>
gcloud secrets versions disable <the-version-you-replaced> --secret=<bundle-container> --project <gcp-project>
fugaro creds ls                                                          # the name is gone
rm -f <bundle-file>                                                      # that file held every credential in the bundle
```

Do this **on your own machine**, keep the file at mode 0600 while it exists, and delete it when you are done: it holds the whole document, not one credential. The container's id is the one `fugaro creds ls` prints, and the version to disable is the one `fugaro creds ls` shows as the version before the new one. The other stop switch is §7's and it is wider: `fugaro budget kill --all` stops the read mint with the rest of the service, because that route reads the operator's switches **before** the bundle, and it is the switch to reach for when you want issuing stopped now rather than the bundle changed.

**Rotation: regenerate the secret at Bitbucket, write the bundle, confirm a mint.** Bitbucket regenerates the secret of the consumer you already have — the key and the workspace stay — and the write is §6's read-modify-write of the one document, with the version it replaced disabled afterwards:

```bash
# at Bitbucket: regenerate the consumer's secret (same key, same workspace)
fugaro creds set bitbucket-read-consumer < <new-consumer-file>
fugaro creds ls
```

**Bitbucket's regenerate step is what ends the secret you are replacing, and it ends it at Bitbucket rather than in the bundle.** The service presents the bundle's `key` and `secret` at Bitbucket's OAuth root on **every** mint, so the moment the secret is regenerated the credential the bundle holds is dead: until the write above lands, every read through the service is refused with a failed exchange rather than with the missing consumer, and the two refusals share their status and their error type, so read the message. Regenerate and write in one sitting: the gap between the two is a window in which every read through the service is refused.

Then **confirm a mint**: `fugaro coordinator show --repo <owner/name> --pr <n>` for a Bitbucket repository (a person's read through the person class, which is the command that uses this consumer), or a sweep tick for the coordinator class. **U13** — whether a token already minted keeps working after the rotation — **is unsettled**: Check 148's own drill measures it on a sandbox (`scripts/live-checks/check148.sh`, the register's `## Check 148`). Until it has run, do not assume either answer: rotate when the reads are quiet, and revoke the old secret at Bitbucket as well once the new one has minted.

**Ownership transfer, when the installing person leaves.** The consumer is theirs, so the transfer is a **new consumer under the new owner's account**, created with read scopes only, and a bundle write that replaces the entry — the `workspace` does not change, and no other entry is touched:

```bash
# at Bitbucket, as the new owner: create a read-scoped consumer for this workspace
fugaro creds set bitbucket-read-consumer < <new-owners-consumer-file>
fugaro creds ls
```

**Delete the old consumer at Bitbucket** once the new one has minted: the bundle's entry is what the read mint reads, and the consumer at Bitbucket is what Bitbucket authenticates, so an old consumer left alive is a credential that can still be exchanged for tokens for this workspace. Transfer it **before** the person's access ends, not after: while they still have access, the two consumers both work and the switch is a bundle write you can look at; after they lose it, every read through the service is refused until a new consumer exists, and the refusal names the missing credential rather than the person.

**Check 148 is this section, run, and it asks for the regeneration.** `scripts/live-checks/check148.sh` is the owner-run drill on a sandbox installation — the stop, the rotation and the ownership transfer above, each confirmed by a read mint, with U13 measured — and its row and section are [docs/gcp-live-checklist.md](../gcp-live-checklist.md)'s. It takes three consumer files, and the third, the same consumer with the regenerated secret, is the one **you write during the run**: the drill asks for it at its rotation step, after its baseline and restore rows have minted on the consumer the bundle holds, waits for your answer, holds what you wrote to the consumer file's own key and workspace, and only then writes it. Do not regenerate the consumer before starting it — the baseline would spend a secret Bitbucket has already killed and the run would measure nothing — and the answer is needed at your own real terminal. **No agent runs any step of it**, and no agent runs any step of this section either: the create, the stop, the rotation and the transfer are yours, and an agent reading this to help someone says which step is theirs and stops.
