# The secrets intake deploys on its own

**Owner:** Dimi Paun. **Date:** 2026-12-05. **Fixes:** CR2 of `docs/coupling-rigidity-audit/report.md`.

## 1. Problem

The secrets intake is the small Cloud Run service behind `fugaro secrets`: it writes a person's credential into Secret Manager under that person's own prefix and never reads one back. It holds no bundle, reads no database and needs no repository table.

Yet `fugaro update` deploys it only beside the credentials service. `deployCredentialsService` (`internal/cli/init_stages.go`) returns early when `infra.CredentialsInstallationFacts` refuses (no repository with a workflow, or no Firebase backend) or the image cannot be resolved, and the intake is written into the tfvars only after that point. `carriedIntake` carries it only where a credentials service block exists. The client finds the intake by rewriting the credentials service's URL (`secretsIntakeServiceURL`, `internal/cli/secrets_intake.go`).

So on a new project, or one with no Firebase backend, there is no intake, and nothing says so: `update` prints only "the credentials service is not deployed: …", and a later `fugaro secrets set` fails on a missing URL or a 404.

## 2. Goal

Every installation gets the intake from `fugaro update`, whatever the state of the credentials service, and `fugaro secrets` finds it.

## 3. Requirements

1. **Its own facts only.** The intake is deployed whenever the image resolves. Neither the repository table nor the Firebase backend gates it.
2. **Its own address.** The client reads the intake's URL from where `update` recorded it, not by rewriting the credentials service's URL. Where the address lives is the reconciliation's to choose, inside the existing trust rule: a person's token goes only to an address from the project's own config file, never the published shared one.
3. **Said, not silent.** When the credentials service is skipped, `update` says so in its own line and the intake's state in another. A `fugaro secrets` refusal names the one fix.
4. **Converges.** An installation at the previous release with no intake gets one at its next `fugaro update`, with a test. One that has both keeps both, unchanged.
5. **Safe with runs in flight** (the update HARD RULE). Deploying the intake changes nothing a run holds.
6. **No new trust.** The intake's reach stays what `SECURITY.md` states: the two name prefixes, no read of a value, the launcher class for callers.

## 4. Out of scope

- The repository half of the credentials service's gating (CR1, CR3): `docs/credentials-identity-repo`.
- Any change to what the intake does once called.

## 5. Acceptance

- A hermetic test: `update` on an installation with no repository with a workflow writes an `intake` block into the tfvars, and no credentials service block.
- The same with no Firebase backend.
- A hermetic test: `fugaro secrets set` reaches the intake on such an installation through the recorded address.
- The update output on such an installation names the skipped service and the deployed intake in separate lines.

## 6. Open questions

1. Is an intake useful before a credentials service exists? Values written then are served only once the service deploys. If that ordering is a problem, say how the CLI tells the person.
2. Does the intake's launcher class or any grant it carries depend on a value only the credentials service block provides today?
