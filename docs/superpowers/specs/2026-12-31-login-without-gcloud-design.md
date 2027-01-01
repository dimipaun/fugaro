# Operators and viewers sign in without gcloud

Date: 2026-12-31. Status: approved by the owner on 2026-12-31; built, not released; owner-run Check 1870 not run.

"Decided" marks what the owner settled in conversation. "Proposed" marks a call made while writing, for the owner to check.

## Why

Installing gcloud is not easy, and requiring everyone to have it is a burden. It is acceptable for admins; it is not for the rest. (Decided.)

Success: a person with a new laptop, no gcloud and no Google Cloud access installs Fugaro, opens the link an admin sent, signs in, and launches and watches runs.

## Goals

- An operator or a viewer never installs gcloud and never needs Google Cloud access of their own. (Decided.)
- Adding, changing or removing one is a roster change: no Terraform and no IAM. (Proposed; it follows from the ground rule that infrastructure does not scale with users.)
- One sign-in system for the CLI and the phone. (Decided.)
- Removing a person stops them within 10 minutes. (Decided.)

## Non-goals

- Admins. They keep gcloud for `setup` and `update`. (Decided.)
- Jobs, services and service-account credentials: unchanged.
- Signing in with the customer's own Firebase project. It can be added if a customer refuses a login we run. (Decided: not in the first version.)
- Microsoft, Apple and email sign-in. The first version takes Google only: launches, pools and secrets are keyed on a person's numeric Google ID. Everyone needs a Google account, and nobody needs gcloud. (Decided.)
- People whose role covers only specific repositories. They stay as they are today, with no cloud access and no launch (D1593), because the shared account could not hold them to their repositories. (Decided.)
- Signing in on a machine with no browser or no OS keychain, such as a server over SSH. People who have gcloud access today keep it there; a new person needs a machine with both. (Proposed.)

## What would make it a failure

- An operator still has to install gcloud, for any command they may run.
- `fugaro update` breaks a person who works today, or needs a second command.
- The public service can reach a model or git credential.
- A session, key or token is written to a file, a log or an error.

## Approaches

1. **Our service performs every operation.** Tightest control, but every list, log, cancel and upload needs a new route.
2. **Our service lends a short-lived Google token. Picked by the owner.** The service checks the person's role and returns a token of a shared account for that role. Most CLI code only changes where its token comes from. Costs: Google's audit logs name the shared account, and a shared account cannot enforce a role held on one repository.
3. **Google exchanges the Firebase token itself.** Google's documentation says Cloud Run does not support this without a service account in between, so it ends near 2 with more setup.

`fugaro login` with a Google OAuth client of our own was dropped: it would ask for full `cloud-platform` access, and each person would still need Google Cloud access.

## The two Firebase projects

- **`fugaro-identity`**: one project, run by the owner, for every customer. It answers "who is this?". Its code is `ee/identitysvc` (D2781).
- **The installation's own Firebase project** answers "what may they do here?": roster, roles and sessions.

Only a new sign-in needs `fugaro-identity`. A refresh stays inside the installation, so an outage of ours stops new sign-ins and nothing else.

## How it works

### First sign-in

1. An admin runs `fugaro invite <email>`, which exists, and sends the link.
2. The person runs `fugaro login <link>`. The link names the project's service, so no local config is needed first.
3. The CLI makes a device key and opens a browser page on `join.fugaro.dev`. The person signs in there against `fugaro-identity`.
4. The page hands a signed, single-use assertion back to the CLI on a loopback address. The assertion is made for this one service and this one request.
5. The CLI presents it to the installation's public service, which makes the checks the phone's pairing makes and answers a session.
6. The CLI keeps the refresh token and the device key in the OS keychain, and writes the project's local config from the answer.

`fugaro logout` ends the session.

**What the first sign-in needs** (decided): an admin's link, or a working gcloud login used once as proof. Being on the roster is not enough, so a break-in at `fugaro-identity` alone opens no project. A gcloud user therefore runs plain `fugaro login`.

After that, `fugaro login` on another computer needs no link, as a phone's restore does today. Two exceptions, both the phone's rules (proposed for computers):

- After an admin disconnects a person's computer, the next sign-in needs a new link.
- In strict mode, every new computer needs an admin's link, and gcloud is not accepted as proof.

One link admits one computer and one phone, each once. (Proposed: today it admits a single device.)

### Every command

- The CLI holds a Google access token that lives **10 minutes** and renews it silently, including during a long `watch`. (Decided.)
- The refresh token is the phone's: replaced on every use, tied to the device key, over after 30 days idle. Each refresh reads the roster again. (Decided.)
- Firebase's own refresh token is not used: it never calls our service, so it could not recheck the roster.
- If the public service is down, a signed-in person stops working within 10 minutes. (Accepted by the owner's choice of 10 minutes.)

### The lent token

- Two shared service accounts per installation, one for viewers and one for operators. Each holds what that role's project-wide members hold today and no more. On Cloud Batch installations the compute root accepts only people and groups as launchers, so it must admit this one operator account by name. Their number never changes with people.
- The public service gets the right to mint tokens for those two accounts and no others.
- The CLI has one place that decides which credential to use. Every client that calls Google's default lookup today goes through it. (Proposed.)
- Order (proposed): an explicit `GOOGLE_APPLICATION_CREDENTIALS`, then a Fugaro session for the selected project, then gcloud's login. An admin who also has a session uses gcloud's login for a command that needs admin.

### Who the person is

- The person's identity is the verified session's email **and numeric Google ID**, never the shared account. The ID is the one gcloud's tokens carry, so existing people keep their pools and secrets. `requested_by`, queue ownership, "mine" filters and role checks all read the session.
- Calls to the private credentials service carry two things: an ID token of the shared account, which opens Cloud Run's front door, and the person's own session identity in the existing `X-Fugaro-Person-Identity` header. The service accepts a shared account only together with a valid person.
- The credentials service reads people from the live roster. The lists `fugaro update` writes into its environment today would make adding a person a Terraform change.
- The secrets intake is a second private service, with no database access. It must work for a signed-in person too. It keeps having none, and asks the credentials service who the person is. (Proposed.)

### Roles

Only people with a project-wide role can sign in; anyone else is refused with a sentence naming the reason. An admin may sign in too and gets the operator token; admin commands still use gcloud (proposed). A person with a project-wide role and a higher one on some repository gets the project-wide token. The credentials service judges a launch for the person, not for the shared account.

## The public service

The private credentials service admits only callers with Google Cloud access. Sign-in therefore uses the separate public service the phone uses (`fugaro-mobile`), which holds no model or git credential and cannot read the secret bundle.

- It is off by default today, behind `mobile.enabled`. `fugaro update` now starts it on every installation, and `mobile.enabled` governs phones only. (Decided; this amends R18 of `docs/mobile-identity-pairing/pairing-rules.md`, which says only that switch starts the service.) `fugaro invite` therefore works with phones off.
- Where an organisation's policy forbids public services, `update` keeps giving operators and viewers personal Google Cloud access, new people included. They use gcloud, and `doctor` says why. (Proposed.)
- **Its reach grows.** Today a compromise can forge a phone's session. After this it can also act as any operator of that installation. This needs an independent security review and a paragraph in `SECURITY.md`.

## Records

Google's logs name the shared account, so the public service writes one audit line per sign-in, refresh, refusal and sign-out: the person, the device, the role and the time. No line carries a token.

## Upgrade

`fugaro update` does all of it: creates the two accounts, starts the public service, and publishes what `login` needs. Runs in flight are untouched.

Proposed for people who use gcloud today:

- They keep their access in this release and switch by running `fugaro login` when they like.
- People added from this release on get no Google Cloud access, except where the public service cannot run.
- A later release removes the remaining personal grants.

## What people see

```
$ fugaro runs ls
not signed in: run fugaro login

$ fugaro login https://join.fugaro.dev/#...
Opening your browser to sign in...
Signed in to acme as ana@example.com (operator)
```

`doctor` stops asking an operator or a viewer for gcloud. Setup docs, the plugin skills, the console and the website say gcloud is for admins only.

## Dependencies

- `fugaro-identity` with Google sign-in. Checks 730 and 737 (the project and its keys) passed on 2026-12-28. Check 731 (the sign-in providers) has not run, and is the owner's.
- The sign-in page on `join.fugaro.dev`. Google sign-in on the web does not wait on Check 733, which is about phones.

## Left to the builder

Command and route spelling, names of the accounts, the session's wire shape, the page's layout, and how to split the work into pull requests, within the rules above.
