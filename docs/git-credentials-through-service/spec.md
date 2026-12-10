# Spec: every git credential goes through the credentials service

Owner, 2026-12-09.

## Goal

The credentials service is the only holder and the only issuer of git credentials: the Bitbucket access token and the GitHub App's private key. No command on a person's machine, no run job, no check job and no Cloud Build build reads either from Secret Manager or from its environment. Each gets a short-lived, repository-scoped token from the service, or nothing.

## Why

A colleague was told the CLI needs its own Bitbucket token because some paths bypass the proxy. Today the token sits in up to three places (the service's bundle, a repository's own secret, the project-wide `bitbucket-token` secret), and which one a path reads depends on the path. Copies drift, a person needs Secret Manager access to the raw token, and a repository that is not switched to the proxy hands its job a credential that reaches the repository itself. One home, one issuer.

## Scope

1. **No opt-in.** Every Bitbucket repository is served by the service; `proxy: true` and the per-repository switch go. Same for GitHub: every repository's App key is the service's.
2. **Reads from a person's machine** (`fugaro image build` reading a catalog entry's Dockerfile, `fugaro followups`, and any other local read) use the service's read path, for both providers.
3. **Writes from a person's machine** (`fugaro project enroll`'s starter pull request, a workspace or project state save into a repository, and any other local push) get their token from the service. Reconciliation finds every such path and proposes how the service admits a person's write.
4. **Builds.** A repository's Cloud Build build and the daily image check get their git credential from the service. The 2026-12-05 withdrawal (B4.9's build half, #4903: the build account cannot mint the ID token the service asks for) is the blocker to solve, not to route around.
5. **The copies go.** The repository-scoped and project-wide Secret Manager containers for `bitbucket-token` and `github-app-key`, their accessors and their mounts are retired. `fugaro update` moves any value the service does not hold yet into it and deletes the copies, with runs in flight safe, and no other operator step.
6. **Storing a credential** is one command that writes it to the service (`fugaro creds set ...`); `fugaro secrets set bitbucket-token|github-app-key` goes.

## Constraints

- The concepts stay orthogonal: no credential in a job's name or definition, nothing that scales with the number of credentials.
- `fugaro update` is the whole upgrade (CLAUDE.md hard rule), including on an installation where a run is in flight.
- No prompt anywhere (no-prompt-policy).
- Every task is a security path.

## Out of scope

Model credentials (Claude accounts, provider keys): covered by no-repo-credential-tie and model-credentials-routing.
