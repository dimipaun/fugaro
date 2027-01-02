package credsvc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// audit.go is C1.13: the service's audit log. One structured line per act of
// the service that touches a credential — an issuance (a proxied model call,
// C1.11), a probe (C1.12), a mint (C2.1) — and one per refusal, so an operator
// can read what the service did with which credential and why it refused what
// it refused.
//
// The line carries the plan's fields and the two the spec and C1.10 add, and
// nothing else: the run, the repository, the job the run reported, the account
// that called, the credential's NAME, the purpose, the tier and the status.
// The plan's task names six of those (run, repository, credential name,
// purpose, tier, status); the job is spec.md's ("every secret issuance and
// proxied call is logged with job, repo, secret name and purpose"), and the
// account that called is C1.10's — "which job called" is the account's answer
// and not the header's (auth.go's verifyJob), so the run's own claim is
// recorded beside the verified one rather than instead of it.
//
// A mobile route's act (the mobile purposes) is the one act class whose
// line names no credential and no run: it is a person's session rather than a
// use of a secret, and the caller's own email is the who it records
// (callerWithoutJobPurpose, credentiallessPurpose). It is audited here like
// every other act because the rule F12 puts on this service is about the
// record an operator reads and not about which fields a given act has: one
// line per act and one per refusal, whatever the act touched.
//
// Two more name the slip a call was admitted under and the launcher that asked
// for it (slip and owner, DS1.6, R5): a credential served under a grant is
// served under a named grant, and an operator reading the line has to be able
// to say which one — and who asked for it — without a second log. Both are set
// only on a line about a call the service VERIFIED a slip for, which is why a
// refusal answered before that (the pairing, the stop switches, a slip the call
// presented and the record refused) carries neither: the field is a fact the
// service had, and it writes no fact it did not.
//
// "And nothing else" is a claim about what the auditor adds: the handler
// renders its own time, level and message, and NewAuditor takes the handler
// rather than a logger so that nothing the service's logger carries — an attr
// or a group it was built with (Logger.With, Logger.WithGroup) — can reach this
// line.
//
// The tier is a model credential's — the cascade's A, B or C — and the App key
// a mint names is not one of those (PurposeMint): a mint carries no tier, and
// a tier on a mint is refused rather than written, because a reader would take
// it for a tier this service assigned. C2.1 mints from the App key in the
// bundle: it audits its mint without recording a tier the key does not have,
// and it does not have to invent one to get a line written.
//
// There is no map and no message a caller composes. Reason is the one sentence
// field: scrubbed, one line, at most 300 runes, and it may carry caller-chosen
// text. The property this file exists for is that a credential's VALUE never
// reaches the log (F32, D143's "every issuance audited by name", Check 94's
// "the audit log carries names, never values"): every other field is a closed,
// typed one, and the scrub removes a held value from Reason too.
//
// Three rules make that hold:
//
//   - the fields are a closed set of typed, named fields (AuditEvent), and
//     every one is held to the rule the rest of the package already holds it
//     to: a run id and a repository slug to token.ValidSegment (the rule the
//     launcher's minter applies and auth.go re-checks), a job name to
//     ValidJobName, an account to foldEmail's printable-ASCII address rule, a
//     credential to ValidCredentialName, a purpose to ValidPurpose, a tier to
//     ValidTier and a status to ValidStatus. A field that cannot be one is
//     refused, and the refusal names the field and never its content;
//   - an event that cannot be recorded is not recorded, and the act it belongs
//     to does not happen: Write returns an error, and a caller that cannot
//     audit an issuance must not make it (D143's fail-closed rule). "Cannot be
//     recorded" is both halves — an event whose fields are not ones this
//     service writes, and a log that is not recording, whether because the
//     handler's level excludes the line or because the handler fails to write
//     it (see line: slog's own LogAttrs would drop either one silently and
//     return no error);
//   - the auditor cannot exist without the service's own redaction
//     (WithAuditScrub), applied to every field before anything else looks at
//     it. That is redactWriter's rule in the gateway, extended to this line:
//     the code that holds the values is the code that removes them, so a value
//     reaches neither the line nor the error a refused line returns. NewAuditor
//     refuses an auditor that was not armed with one, because the field rules
//     alone cannot tell a value from a name — a value is one clean header
//     value, which is what ValidCredentialName accepts — so a caller that
//     forgot to arm one must get no auditor rather than a leaking one. C1.11's
//     bundle loader is what arms it.
//
// Everything the line carries is text from another writer — a slug, a job
// name, an account, a credential's name — so every field is put through
// internal/safetext before it is written: an escape sequence or a bidi control
// in a name must not reach the terminal or the log viewer.

// maxAuditReasonRunes bounds a line's reason: a sentence an operator reads, never a payload.
const maxAuditReasonRunes = 300

// The purposes: what a credential was issued for. A closed set, for the reason
// the wire contract's reasons are one (ValidReason): the field is written into
// a line an operator reads and greps, so a purpose a caller invents is that
// caller's own text and is refused rather than recorded.
const (
	// PurposeForward is a proxied model call: the credential was attached to
	// a request the service forwarded (C1.11).
	PurposeForward = "forward"
	// PurposeProbe is the minimal call C1.12 makes on a backed-off credential
	// before real work is routed to it again. A probe that fails is recorded
	// with the status of the mark it leaves (ReasonExhausted: the credential
	// stays held, for longer), and a probe that succeeds with StatusOK.
	PurposeProbe = "probe"
	// PurposeMint is a GitHub App installation token minted from the App key
	// in the bundle (C2.1). The credential's name is the App key's.
	//
	// The App key is not a model credential of the cascade: it has no tier, so
	// a mint's event carries no tier, and one that carries a tier is refused
	// (checked) rather than recorded. A mint C2.1 cannot audit without writing
	// a tier the App key does not have would be a mint this file had made
	// unauditable.
	PurposeMint = "mint"
	// PurposeReviewSign is the signature a review run asks the service for over
	// its artifact's digest (C3.9e). The credential's name is the account's
	// review-signing key (config.ReviewSigningKeySecret), which — like the App
	// key — is not a model credential of the cascade and has no tier, so a sign
	// line carries the key's name and no tier, and a tier on it is refused
	// (checked) rather than recorded. See credentialWithoutTier.
	PurposeReviewSign = "review_sign"
	// PurposeReviewVerify is the answer a verifier is given about a verdict's
	// signature (C3.9f). The credential's name is the same account's
	// review-signing key: it is the key the answer was COMPUTED with, even
	// though the caller supplied no credential at all. Like a sign's it has no
	// tier (see credentialWithoutTier), and its line is the one line of this
	// service that carries neither a run nor a job — a verifier holds no run
	// identity and is not a job of this installation, so the act is the
	// purpose, the credential and the status (spec §5.5).
	PurposeReviewVerify = "review_verify"
	// PurposeBitbucketRead is a person's or the coordinator's read of a
	// Bitbucket repository through the proxy (bitbucketproxy_person.go). Its
	// credential is the bundle's Bitbucket token, which has no tier, and its
	// line carries a repository and no run: the caller holds no job (see
	// callerWithoutJobPurpose and repositoryOnlyPurpose).
	PurposeBitbucketRead = "bitbucket_read"
	// PurposeBitbucketFetch is an operator's git fetch through the same route,
	// which hands over the source (#7129).
	PurposeBitbucketFetch = "bitbucket_fetch"
	// PurposeGitHubRead is the read-only GitHub installation token a person
	// asks the service for (the GitHub read mint, githubread.go). The
	// credential's name is the App key's (config.GitHubAppKeySecret), which is
	// what the service signs the mint's JWT with — the same credential a
	// PurposeMint line names and for the same reason, which is why the purpose
	// and not the credential is what tells the two acts apart.
	//
	// It is not a model credential of the cascade and has no tier, so a line
	// for it names a credential and no tier (see credentialWithoutTier). Its
	// line carries a repository and no run, like a Bitbucket read's: the caller
	// is a person, who holds no run identity (callerWithoutJobPurpose,
	// repositoryOnlyPurpose).
	PurposeGitHubRead = "github_read"
	// PurposeGit is one request of a run's own git traffic that this service
	// forwarded to bitbucket.org (B1.5): a fetch, the receive-pack ref
	// advertisement, or a push. The credential's name is the bundle's Bitbucket
	// token (config.BitbucketSecret), which — like the App key and the read
	// consumer — is not a model credential of the cascade and has no tier, so a
	// line of this purpose names the token and no tier (see
	// credentialWithoutTier).
	//
	// It is the purpose of the run's git calls and not of its Bitbucket REST
	// ones (PurposeBitbucketAPI), so an operator reading the service's lines can
	// tell a fetch from a pull-request read without a second field. A pushed
	// ref never reaches such a line: the line names the run, the repository and
	// the token, and the ref class of a refused push is the service's own log
	// line's (G7, the no-echo rule).
	PurposeGit = "git"
	// PurposeBitbucketAPI is one Bitbucket REST call of a run that this service
	// forwarded to api.bitbucket.org (B1.5): one of the calls
	// bitbucket.Provider makes and no other. Its credential and its tier rule
	// are PurposeGit's, from the same bundle entry.
	PurposeBitbucketAPI = "bitbucket-api"
	// PurposeSlipGrant is a launcher's request for a run's grant (DS1.3, D1937):
	// the call that writes the slip a run's credentials hang on. Its line names
	// the verified launcher and NO run, no job and no credential — the call is
	// the launcher's own act, made before the run exists, and the slip it writes
	// holds names rather than a value. It is the second purpose whose caller is
	// not a run (callerWithoutJobPurpose).
	//
	// A grant that GRANTS issues no credential — it writes a record — so a
	// StatusOK line of this purpose names none (credentiallessPurpose) and the
	// act is recordable as an audit line: the workspace's own grant writes one
	// (WC4, R3), and the installation's own grant route, which this plan leaves
	// exactly as it was (A3), still writes none. On either route the service's
	// own line names the slip it wrote and the run the launcher asked for, which
	// is where an operator reads those back.
	PurposeSlipGrant = "slip_grant"
	// PurposeSlipClaim is a run's claim of its slip (DS1.3, D1941): the run's
	// first call, which presents the identity and the job account the slip binds
	// and is answered the claim secret it must present on every call after.
	//
	// Its line is an ordinary job-class one — the run, its repository, the job
	// the run reported and the verified account — because the claim's whole
	// admission is that verified identity. Every refusal a claim answers after
	// it is recorded with this purpose, the presented claim secret included: a
	// line names the field that was wrong and never what the call sent, so the
	// one value of this act that is a credential reaches no line.
	//
	// A claim that CLAIMS writes no line, for the grant's reason: the act is one
	// a StatusOK line cannot record, because what it answers is a secret and not
	// a credential of the cascade. The service's own line carries it, and that
	// line is where the execution name the claim reported is recorded (F7).
	PurposeSlipClaim = "slip_claim"
	// PurposePoolDesignate is a launcher's own designation of the pool its runs
	// in this project are served from (R26, PL4): the one act that writes the
	// record the launcher's-pool lookup reads, over the route of
	// designation_route.go.
	//
	// Its line names the verified launcher and NO run, no job and no credential,
	// and for the grant's reasons exactly: the act is a launcher's own statement
	// about itself, made with a token that holds no run identity — the runs it
	// answers for do not exist yet — and it writes a record of NAMES (the
	// principal, the project and the pool), so nothing on the path reads a
	// bundle entry or names one a line could carry (callerWithoutJobPurpose,
	// credentiallessPurpose).
	//
	// The record is display data every launcher of the project can read (R26),
	// so the line is what an operator greps to see WHO designated a pool, and
	// the store's own node is where the pool's name is read back.
	PurposePoolDesignate = "pool_designate"
	// PurposeMergeMint is the short-lived GitHub installation token the
	// installation's orchestrator daemon asks this service for on the merge mint
	// (E16, D2049), once the mint's gate has passed: the pull request is still at
	// the head the call named, and no ruleset covering its base lets the App
	// bypass branch protection. The credential's name is the App key's
	// (config.GitHubAppKeySecret), which is what the service signs the mint's JWT
	// with — the same credential a PurposeMint and a PurposeGitHubRead line names
	// and for the same reason, so the PURPOSE is what tells the three acts apart.
	//
	// It is not a model credential of the cascade and has no tier, so a line for
	// it names a credential and no tier (see credentialWithoutTier). Its line
	// carries a repository and no run, like the read mints': the caller is the
	// orchestrator daemon, which holds no run identity and is not a job of this
	// installation (callerWithoutJobPurpose, repositoryOnlyPurpose).
	PurposeMergeMint = "merge_mint"
	// PurposeBitbucketMerge is one merge the service asked Bitbucket for, for the
	// orchestrator daemon (D4981): the merge mint's line with the chosen Bitbucket
	// token's name, written before the merge because a merge cannot be undone.
	PurposeBitbucketMerge = "bitbucket_merge"
	// PurposeBitbucketDraft is one pull request the service marked ready, or made
	// a draft again, for the orchestrator daemon: the merge's line.
	PurposeBitbucketDraft = "bitbucket_draft"
	// PurposeWorkflowSecret is one of a repository's workflow secrets served to
	// the job of the workflow that declares it (B3.2, G19): the act the
	// workflow-secrets route answers when the job's own mount has been taken
	// away (B3.8, F33) and the runner fetches the value at bootstrap (B3.4).
	//
	// The credential its line names is the CONTAINER the value was read from —
	// the record's own answer for the variable the call named
	// (creds.WorkflowSecret.ID), which is the only fact that says where a run's
	// value came from, and a name and never a value. It is not a model
	// credential of the cascade and was selected at no tier, so a line for it
	// names a credential and no tier (see credentialWithoutTier).
	//
	// Its caller is a run's own job, so the line carries the run, its
	// repository, the job the run reported and the verified account like every
	// other job-class line: nothing here is a person's act.
	PurposeWorkflowSecret = "workflow-secret"
	// PurposeLabel is one label read or one label write this service performs on
	// the pull requests of the installation's orchestrator daemon (the label
	// route, D2439, F5): the service performs the act itself and no token leaves
	// it, because GitHub has no label-only permission and a token handed out for
	// labels would be a pull-request write credential on the whole repository.
	//
	// The credential a line of this purpose names is the App key the service
	// mints its own token from — the same credential a mint, a read mint and a
	// merge mint name, which is why the purpose is what tells the four acts
	// apart. It is not a model credential of the cascade and has no tier, so a
	// line for it names a credential and no tier (see credentialWithoutTier).
	//
	// Its line carries a repository and no run, like the read mints' and the
	// merge mint's: the caller is the orchestrator daemon, which holds no run
	// identity and is not a job of this installation (callerWithoutJobPurpose,
	// repositoryOnlyPurpose).
	PurposeLabel = "label"
	// PurposeLadderComment is one ladder comment posted on a pull request for the
	// orchestrator daemon: the label call's shape, a repository and no run.
	PurposeLadderComment = "ladder-comment"
	// PurposeIssue is one issue read or one issue creation this service
	// performs on the repository of the installation's orchestrator daemon (the
	// issue route, D2718, B3): the service performs the act itself and no token
	// leaves it, because GitHub has no issue-only permission either and a token
	// handed out for issues would be an issue write credential on the whole
	// repository.
	//
	// The credential a line of this purpose names is the App key the service
	// mints its own token from — the same credential a mint, a read mint, a
	// merge mint and a label call name, which is why the purpose is what tells
	// the five acts apart. The token itself is this route's own set
	// (`issues: write`, D2718) and not the label route's: the credential NAME is
	// what a line carries, and a name says which key signed the mint and not
	// which permissions it asked for. It is not a model credential of the
	// cascade and has no tier (credentialWithoutTier).
	//
	// Its line carries a repository and no run, like the read mints', the merge
	// mint's and the label route's: the caller is the orchestrator daemon, which
	// holds no run identity and is not a job of this installation
	// (callerWithoutJobPurpose, repositoryOnlyPurpose).
	PurposeIssue = "issue"
	// PurposePersonAct is one push a person asked the service to make to a
	// Bitbucket repository (the person act route, G2, D3900): a starter
	// fugaro.yaml or a state save, with the bundle's own token, which no
	// caller sees. Its line names the person, the repository's slug and the
	// token's name, and no run or job: the caller holds no run identity.
	PurposePersonAct = "person_act"
	// PurposePersonCheck is one App or Bitbucket token check a person asked the
	// service to make (G3, D3902): the answer is a verdict and holds no value.
	// Its line names the person, the repository's slug when the check names one
	// and the credential checked, and no run or job.
	PurposePersonCheck = "person_check"
	// PurposeRunProjects is a run asking for its repositories' Bitbucket
	// projects (D4744). A refused caller of another class has no run and no job.
	PurposeRunProjects = "run_projects"
	// PurposeFollowUpTrust is a run asking which commenters hold a role on its
	// repository (docs/followup-trust, R3). Its line names no credential and no
	// account ID. A refused caller of another class has no run and no job.
	PurposeFollowUpTrust = "followup_trust"
	// PurposePersonProjects is a person asking for the projects of repositories
	// they name (D4745). Its line names no repository, run or job.
	PurposePersonProjects = "person_projects"
	// PurposePersonVerify is the secrets intake asking who a signed-in computer's
	// person is.
	PurposePersonVerify = "person_verify"
	// PurposeSettleMint is one settle token the coordinator asked for (G10b,
	// D3910): bound to a change set's repositories and heads. Its line names the
	// coordinator, one repository of the set per line, and no run or job.
	PurposeSettleMint = "settle_mint"
	// PurposeBuildToken is the read-only installation token a catalog build is
	// answered with (B1, D2301): ONE token covering the repositories of the
	// entry its request named, which the service read from the published image
	// map.
	//
	// The credential a line of this purpose names is the App key the service
	// mints with — the same credential a mint, a read mint, a merge mint and a
	// label call name — and the purpose is what tells the five acts apart. It is
	// not a model credential of the cascade and has no tier, so a line for it
	// names a credential and no tier (credentialWithoutTier).
	//
	// Its caller is the project's build identity (B5), which holds no run
	// identity and is not a job of this installation (callerWithoutJobPurpose).
	// Its line carries NO repository: the act is one token over several, and a
	// line naming one of them would say the mint was for that one. So the
	// purpose is deliberately not one of repositoryOnlyPurpose's, and its line
	// names neither a repository nor a run.
	PurposeBuildToken = "build_token"
	// PurposeBuildGrant is the Bitbucket half of the same act (B1, R6, D2302):
	// the service pairs a build's identity to the repositories of the entry its
	// request names and answers a proxy grant, and the build holds no token at
	// all — what a call presents at the proxy is the build's own ID token.
	//
	// It names no credential, and a grant that GRANTS therefore writes no
	// StatusOK line: StatusOK requires a credential (checked), and this act
	// issues none — the pairing is what the build's git traffic is served
	// against. It is the slip grant's own shape (PurposeSlipGrant), and for the
	// same reason. The purpose is still one this service has an act for, so
	// every refusal of the Bitbucket half after the caller is verified is
	// recorded with it, which is what an operator greps to see a build that
	// could not be paired.
	//
	// Its caller is the project's build identity (callerWithoutJobPurpose) and
	// its line carries no repository, for PurposeBuildToken's reason.
	PurposeBuildGrant = "build_grant"
	// PurposeBuildGit is one request of a BUILD's git traffic that this service
	// forwarded to bitbucket.org (B1, rule 9): the data plane of the identity
	// PurposeBuildGrant pairs. It is PurposeGit's act for a caller that is not
	// a run — the build clones and fetches the entry's repositories, and the
	// service forwards with the installation's own Bitbucket token (R9), which
	// is the credential a line of this purpose names, and it names no tier
	// (credentialWithoutTier) for the same reason.
	//
	// It is the purpose of a build's git calls and not of its Bitbucket REST
	// ones (PurposeBuildBitbucket), so the operator's lines tell the two apart
	// exactly as a run's do. Its caller is the project's build identity
	// (callerWithoutJobPurpose, which is what admits a line with a caller and
	// no job at all), and its line carries a repository and no run
	// (repositoryOnlyPurpose): the repository is the pairing's own answer for
	// this call — the one the call is served for — and a build holds no run
	// identity for a line to name.
	PurposeBuildGit = "build_git"
	// PurposeBuildBitbucket is one Bitbucket REST call of a BUILD that this
	// service forwarded to api.bitbucket.org (B1, rule 9), and it is
	// PurposeBitbucketAPI's act for the same caller: the entry's build reads
	// what its bake steps need, and a write of it is refused under the
	// read-only identity the pairing is served as (proxyIdentity). Its
	// credential and its other rules are PurposeBuildGit's.
	PurposeBuildBitbucket = "build_bitbucket_api"
	// PurposeBuildProxy is a BUILD's proxy call whose kind could not be named:
	// the classification (internal/gitproxy) refused the path, so whether the
	// call was git's or the Bitbucket API's is a fact this service does not
	// have, and neither PurposeBuildGit nor PurposeBuildBitbucket may be
	// written for it.
	//
	// It exists because the run route's answer to the same question — a
	// purpose-less line — is not admissible for a build: the line's only
	// subject is a verified CALLER (a build holds no run and no job), and
	// naming a caller without a job is a purpose's own property
	// (callerWithoutJobPurpose), so an empty purpose here would leave a refusal
	// of a verified build recorded nowhere at all. What the line says instead
	// is the act it was: a proxy call of the project's build identity, which is
	// what an operator greps for a build that reached this route with a path
	// the service does not classify.
	//
	// Its line names no credential (nothing was classified, so which of the two
	// the call would have been served with is as unknown as its kind: see
	// credentialWithoutTier), and it carries no repository for the same reason
	// — the repository a build may even ask for is read off the classification
	// the call did not get.
	PurposeBuildProxy = "build_proxy"
	// PurposeContextToken is the read-only installation token a RUN is answered
	// with for its context repositories (C5b, D613): one token per App
	// installation over the repositories the run's own identity names and
	// reads, which is the reach the run has beyond its own repository and the
	// only one it has.
	//
	// The credential a line of this purpose names is the App key the service
	// mints with — the same credential a mint, a read mint, a merge mint, a
	// label call and a build's mint name, and the purpose is what tells the six
	// acts apart. It is not a model credential of the cascade and has no tier,
	// so a line for it names a credential and no tier (credentialWithoutTier).
	//
	// Its caller IS a job of this installation — the launching run's — so it is
	// not one of callerWithoutJobPurpose's, and its line carries the run and
	// the job like a mint's. It carries the run's OWN repository and never one
	// of the context repositories: which repositories a call was served for is
	// a property of the call and not of the run, and a line that named one of
	// them would read as a mint for that repository's own run. The refusal a
	// call is refused for names the repository it was refused for, and the
	// purpose is what tells an operator that a run read beyond its own
	// repository at that instant.
	PurposeContextToken = "context_token"
	// PurposeActionsToken is the read-only Actions token a run reads its own
	// repository's full CI with (D5001). Signed with the App key, no tier.
	PurposeActionsToken = "actions_token"
	// PurposePersonActions is a person's or the orchestrator's `actions: read`
	// token for one repository (D5417). Shaped as a PurposeGitHubRead line.
	PurposePersonActions = "person_actions_token"
	// PurposeStorageToken is the token a RUN opens its own repository's slice of
	// the runs bucket with (RS3, D3601, F18, F20): the act the storage token
	// route answers when it asks the security token service for a Credential
	// Access Boundary token cut down to the four prefixes of the run's
	// repository (storagetoken.go).
	//
	// The credential a line of this purpose names is the RUNS BUCKET the service
	// cut the account's token down to — the endpoint's own name for what it
	// issues from, which is what the mint's App key and a read mint's consumer
	// are for their routes, and the one name an operator greps to see a run that
	// opened the bucket at an instant. It is not a model credential of the
	// cascade and was spent on no call, so a line for it names a credential and
	// no tier (credentialWithoutTier). It is NOT the credential's value: the
	// downscoped token appears in the answer alone (G18), and neither the
	// account's own token nor the boundary token can reach a line.
	//
	// Its caller IS a job of this installation — the launching run's — so it is
	// not one of callerWithoutJobPurpose's, and its line carries the run, the
	// repository and the job like a mint's.
	PurposeStorageToken = "storage_token"
	// The mobile purposes are one family: the acts of the phone's routes
	// (P3, P4, K2) and of the self-code route a computer calls, which credsvc's
	// code answers through the second, public Cloud Run service of the same image
	// (D2782 as amended, F31). A purpose of
	// its own per route is what tells a mobile act from a run's in a line an
	// operator greps, and the set below is closed, so a route whose purpose is
	// not a member of it is a route none of whose refusals this service could
	// record at all.
	//
	// Their caller is the member's own email address — the address the
	// identity project's assertion, or the Google ID token, was verified for, which is the account this
	// file's validAccount holds a caller to — and never a job of this
	// installation: a person is not a job, so all of them are
	// callerWithoutJobPurpose's and their line carries no run and no job.
	//
	// And their act touches no credential of the installation's at all: the
	// service verifies an assertion, reads and writes the installation's own
	// records and issues a session token of its own, so nothing on this path
	// reads a bundle entry, presents a secret to another system or names one a
	// line could carry. A mobile line therefore names no credential either,
	// which is what credentiallessPurpose says and the only shape in this file
	// that does.
	//
	// PurposeMobilePair is a phone pairing with a project: the invite's nonce
	// consumed once, the assertion's policy applied, and a device node, a
	// refresh token and a first custom token issued (D2785).
	PurposeMobilePair = "mobile_pair"
	// PurposeMobileRefresh is a phone's session refresh: the device-key-bound
	// refresh token rotated, membership and role re-checked, and a one-hour
	// custom token signed by the credentials service (D2783).
	PurposeMobileRefresh = "mobile_refresh"
	// PurposeMobileRestore is a new device restoring a session without a QR:
	// the single-use challenge consumed, the assertion bound to it verified and
	// the same policy applied as pairing applies, the project's strict switch
	// being what refuses it instead (D2784).
	PurposeMobileRestore = "mobile_restore"
	// PurposeMobileRevoke is a phone revoking its own session (the contract's
	// revoke-self): the caller's refresh family revoked, so the session it was
	// holding ends (D2794, F32).
	PurposeMobileRevoke = "mobile_revoke"
	// PurposeMobileInvite is a phone reading what an invitation offers before it
	// pairs. It uses nothing up, so it is never recorded as a pairing.
	PurposeMobileInvite = "mobile_invite"
	// PurposeMobileSelfCode is a member asking for a code for their own phone. Its
	// caller is the address of the Google sign-in the call carried.
	PurposeMobileSelfCode = "mobile_self_code"
	// The computer purposes are `fugaro login`'s routes. Their lines have a mobile
	// line's shape, and may name the computer and the role beside the person.
	PurposeComputerLogin   = "computer_login"
	PurposeComputerRefresh = "computer_refresh"
	PurposeComputerLogout  = "computer_logout"
)

// ValidPurpose reports whether purpose is one this service records an act
// under. Most are purposes it issues a credential for; the mobile ones are
// acts of its own that issue a session and touch no credential
// (credentiallessPurpose), and they are in this one set because the line
// carries one purpose field either way.
func ValidPurpose(purpose string) bool {
	switch purpose {
	case PurposeForward, PurposeProbe, PurposeMint, PurposeReviewSign, PurposeReviewVerify, PurposeBitbucketRead, PurposeBitbucketFetch, PurposeGitHubRead,
		PurposeGit, PurposeBitbucketAPI, PurposeSlipGrant, PurposeSlipClaim, PurposePoolDesignate, PurposeMergeMint, PurposeBitbucketMerge, PurposeBitbucketDraft, PurposeWorkflowSecret, PurposeLabel, PurposeLadderComment, PurposeIssue, PurposePersonAct, PurposePersonCheck, PurposeRunProjects, PurposeFollowUpTrust, PurposePersonProjects, PurposePersonVerify, PurposeSettleMint, PurposePause, PurposePauseCancel, PurposePauseResume, PurposePauseRequest,
		PurposeBuildToken, PurposeBuildGrant, PurposeBuildGit,
		PurposeBuildBitbucket, PurposeBuildProxy, PurposeContextToken, PurposeActionsToken, PurposePersonActions,
		PurposeStorageToken,
		PurposeMobilePair, PurposeMobileRefresh, PurposeMobileRestore, PurposeMobileRevoke, PurposeMobileInvite, PurposeMobileSelfCode,
		PurposeComputerLogin, PurposeComputerRefresh, PurposeComputerLogout:
		return true
	}
	return false
}

// credentialWithoutTier reports whether a purpose's credential is one the
// cascade never had: the App key a mint signs a JWT with — and the same key
// under the three other purposes that sign with it, a read mint, a merge mint
// and a label call — the review-signing key
// a sign line or a verify line names, the bundle's Bitbucket token a git or a
// Bitbucket-API line names (B1.5), and the container a workflow-secrets line
// names (B3.2) — the Secret Manager entry a workflow secret's value stands in,
// which the cascade never selected and which is therefore at no tier — and the
// same key again under a build's mint (B1, PurposeBuildToken). None is a
// model credential, none is spent on a call, and none therefore has a tier — so
// a line of one of these purposes names a credential and NO tier, and a tier on
// it is a tier this service never assigned.
//
// The build's GRANT (PurposeBuildGrant) is deliberately not one of these: it
// names no credential at all — a grant issues none — so the both-or-neither
// rule below holds its two empty fields and needs no exemption.
//
// It is one function because the two rules that read it (the tier refusal and
// the both-or-neither rule, checked) have to agree about who the exemption
// covers: a purpose added to one and not the other would be a line that is
// refused for a credential it correctly carries.
func credentialWithoutTier(purpose string) bool {
	return purpose == PurposeMint || purpose == PurposeReviewSign ||
		purpose == PurposeReviewVerify || purpose == PurposeBitbucketRead || purpose == PurposeBitbucketFetch ||
		purpose == PurposeGitHubRead || purpose == PurposeGit ||
		purpose == PurposeBitbucketAPI || purpose == PurposeMergeMint || purpose == PurposeBitbucketMerge || purpose == PurposeBitbucketDraft ||
		purpose == PurposeWorkflowSecret || purpose == PurposeLabel || purpose == PurposeLadderComment ||
		purpose == PurposeIssue || purpose == PurposePersonAct || purpose == PurposePersonCheck || purpose == PurposeSettleMint ||
		purpose == PurposeBuildToken || purpose == PurposeBuildGit ||
		purpose == PurposeBuildBitbucket || purpose == PurposeBuildProxy ||
		purpose == PurposeContextToken || purpose == PurposeActionsToken || purpose == PurposeRunProjects || purpose == PurposePersonProjects ||
		purpose == PurposeStorageToken || purpose == PurposePersonActions
}

// callerWithoutJobPurpose reports whether a line records a caller's act rather
// than a run's: a verifier's, a read mint's — whose callers are a person or
// the coordinator (BB5) — a slip GRANT's, whose caller is a launcher and
// holds no run identity either, because the run it names does not exist yet
// (DS1.3, D1937), and a merge mint's or a label call's, whose caller is the
// installation's orchestrator daemon (E16, D2439). All of them hold no run
// identity and are not a job of this installation, so the Caller-without-Job
// rule and the StatusOK line's "a run and a job, or neither" rule are relaxed
// for them and for no other purpose — a job purpose that dropped its job is
// still refused, which is what TestReadMintAuditShapeRefusedUnderJobPurposes
// pins for the shape BB4 adds. The project's build identity is the sixth of
// them (B1): it is the account a catalog build runs as, and it holds no run
// identity either, so every purpose of its own is here — the two the build
// route answers under and the three a build's proxy calls are recorded under.
// A designation (PurposePoolDesignate) is the launcher's own act and comes with
// the grant's (PL4): the same caller, the same class of route, and no run for
// either to name.
//
// The mobile routes' are the next (P0): their caller is the member's own
// email address the assertion was verified for, and a phone is not a job of
// this installation either. A pause's cancel (PurposePauseCancel) is the
// designation's own shape one step further (PR10, D3197): the launcher's act
// about a run it launched, made with its own token and no run identity, so its
// line names a run and a repository and no job.
func callerWithoutJobPurpose(purpose string) bool {
	return purpose == PurposeReviewVerify || purpose == PurposeBitbucketRead || purpose == PurposeBitbucketFetch ||
		purpose == PurposeGitHubRead || purpose == PurposePersonActions || purpose == PurposeSlipGrant ||
		purpose == PurposePoolDesignate || purpose == PurposePauseCancel ||
		purpose == PurposePauseRequest ||
		purpose == PurposePauseResume ||
		purpose == PurposeMergeMint || purpose == PurposeBitbucketMerge || purpose == PurposeBitbucketDraft || purpose == PurposeLabel || purpose == PurposeLadderComment ||
		purpose == PurposeIssue || purpose == PurposePersonAct || purpose == PurposePersonCheck || purpose == PurposeSettleMint ||
		purpose == PurposeBuildToken || purpose == PurposeBuildGrant ||
		purpose == PurposeBuildGit || purpose == PurposeBuildBitbucket ||
		purpose == PurposeBuildProxy || purpose == PurposeRunProjects || purpose == PurposeFollowUpTrust || purpose == PurposePersonProjects || purpose == PurposePersonVerify ||
		purpose == PurposeMobilePair || purpose == PurposeMobileRefresh ||
		purpose == PurposeMobileRestore || purpose == PurposeMobileRevoke ||
		purpose == PurposeMobileInvite || purpose == PurposeMobileSelfCode ||
		computerPurpose(purpose)
}

// computerPurpose reports whether a line records an act of a person's computer.
func computerPurpose(purpose string) bool {
	return purpose == PurposeComputerLogin || purpose == PurposeComputerRefresh || purpose == PurposeComputerLogout
}

// credentiallessPurpose reports whether a purpose's line names no credential at
// all. Two families are. The mobile ones, whose acts are a person's session
// rather than a use of one: the service verifies an assertion the identity
// project signed, reads and writes the installation's own records and issues a
// token of its own, and nothing on that path reads a bundle entry or presents a
// secret to another system. And a slip GRANT (PurposeSlipGrant), whose act is
// the launcher's ask and not a use either: it issues no credential and reads no
// bundle entry — it writes a record — so a name on its line would be an entry
// this service never read. WC4's grant line is this family's first writer.
//
// A designation (PurposePoolDesignate) is the third of the family and the
// grant's own shape one step further (PL4): the launcher's act, writing a
// record of names, over the route that is the only writer of it.
//
// The line is the narrowest in the file for the same reason: the act holds no
// run identity and is not a job of this installation, so it names neither a run
// nor the repository that run belongs to nor a job, and any of the three on one
// is refused as unexpected — the shape a route that filled the event from the
// wrong identity would write, and a phone's act recorded under a run and a job
// that never carried it is a line an operator reads as a verified identity.
//
// It is NOT credentialWithoutTier, which is the opposite shape and is
// deliberately kept apart from it: that one's purposes DO name a credential and
// have no tier to pair with it, while a credentialless purpose names neither
// half. So the both-or-neither rule below holds these lines' two empty fields
// unchanged, and only the OK line's own requirement has to know about this set.
func credentiallessPurpose(purpose string) bool {
	switch purpose {
	case PurposeMobilePair, PurposeMobileRefresh, PurposeMobileRestore, PurposeMobileRevoke, PurposeMobileInvite, PurposeMobileSelfCode,
		PurposeComputerLogin, PurposeComputerRefresh, PurposeComputerLogout,
		PurposeSlipGrant, PurposePoolDesignate, PurposePersonVerify:
		return true
	}
	return false
}

// repositoryOnlyPurpose reports whether a line names a repository and no run:
// the read mint's, whose act is the repository the token was minted for, the
// merge mint's and a label call's, whose acts are the repository they were made
// for. The verify purpose is not one of these — its line carries no repository
// — so the both-or-neither rule that ties a repository to its run (checked) is
// relaxed for these purposes alone, and a repository recorded under any other
// purpose is refused exactly as it is today.
//
// A build's proxy purposes are the third group (B1, rule 9): the repository
// their lines carry is the pairing's answer for that call, and a build holds no
// run identity for a line to tie it to — which is the whole shape of the build
// class, and why its two issuing purposes (PurposeBuildToken,
// PurposeBuildGrant) are deliberately NOT here: their acts are one credential
// over several repositories, or no credential at all.
func repositoryOnlyPurpose(purpose string) bool {
	return purpose == PurposeBitbucketRead || purpose == PurposeBitbucketFetch || purpose == PurposeGitHubRead || purpose == PurposePersonActions ||
		purpose == PurposeMergeMint || purpose == PurposeBitbucketMerge || purpose == PurposeBitbucketDraft || purpose == PurposeLabel || purpose == PurposeLadderComment ||
		purpose == PurposeIssue || purpose == PurposePersonAct || purpose == PurposePersonCheck || purpose == PurposeSettleMint ||
		purpose == PurposeBuildGit || purpose == PurposeBuildBitbucket ||
		purpose == PurposeBuildProxy || purpose == PurposePersonProjects
}

// StatusOK is the one status that is not a refusal: a credential answered —
// an issuance, or a probe that succeeded.
const StatusOK = "ok"

// StatusProviderUnreachable is a call the model provider never answered. It is
// a log word only: the run is answered the model API's error envelope
// (refuseSend), so the wire has no type for it.
const StatusProviderUnreachable = "provider_unreachable"

// ValidStatus reports whether status is one an audit line carries. A status is
// the wire contract's own vocabulary plus StatusOK, and not a set of its own:
// the two are read together — the runner's halt message
// comes from the contract's error type, and the operator's line from this
// field — so a status the contract cannot express is a status this service
// cannot reach. The contract's reasons say why a credential was not used
// (exhausted, broken, not_admitted, stopped) and its error types say why the
// call itself was refused (exhausted_until, unverified_run_identity,
// unverified_job_identity, state_unavailable, request_refused,
// no_candidate_credentials, issue_gone,
// provider_not_served, provider_not_allowed, workflow_secret_not_allowed,
// workflow_secret_unmarked, workflow_secrets_off,
// multiple_personal_pools).
func ValidStatus(status string) bool {
	return status == StatusOK || status == StatusProviderUnreachable || ValidReason(status) || validErrorType(status)
}

// validErrorType reports whether s is one of the refusal body's error types
// (wire.go, provider_wire.go). It is the reader's half of a closed set the
// writer already owns — all of them, the request-shape refusal
// included: the answer path records that refusal like the rest (server.go), so
// this set is the wire's own vocabulary and not a subset of what this service
// happens to answer today.
//
// The provider route's two are here for that reason and not because a path
// answers them today: a set that stopped at the eight would leave a refusal of
// either — a routed call the published policy does not allow, and one no bundle
// entry serves (KS4, R11) — with NO line at all, which is the one state the
// audit contract does not have.
//
// C1's three are the same case one step further out: version 2's route does not
// exist yet, but the codes it will refuse with and this vocabulary are one
// contract, and a code a route answers while the line cannot record it would be
// a verified refusal written down nowhere — the state the paragraph above is
// about, arrived at silently.
func validErrorType(s string) bool {
	switch s {
	case ErrorExhaustedUntil, ErrorUnverifiedRunIdentity, ErrorUnverifiedJobIdentity, ErrorStateUnavailable, ErrorRequestRefused, ErrorNoCandidateCredentials, ErrorIssueGone, ErrorProviderNotServed, ErrorProviderNotAllowed, ErrorRunEnded, ErrorMergeRefused:
		return true
	case ErrorSlipOwnerRemoved:
		// D3146's, answered on a call under a workspace slip whose owner the
		// roster no longer lists: a run halted by it is explained by this
		// line or by none.
		return true
	case ErrorWorkflowSecretNotAllowed, ErrorWorkflowSecretUnmarked, ErrorWorkflowSecretsOff:
		return true
	case ErrorMultiplePersonalPools, ErrorNoPool:
		return true
	}
	return false
}

// AuditEvent is one audited act: exactly the fields the line carries, and no
// other. Every one is a name, a tier, a purpose or a status — never a
// credential's value, and there is no field a value could be written into.
//
// Which fields a line must have depends on what it records. A line whose
// status is StatusOK says a credential was used, so it names the whole act:
// the run and its repository, the job and the account, the credential and its
// tier, and the purpose. A refusal carries only what was known when it was
// refused — a call refused before the run identity was verified has no run to
// name, and one refused because the operator stopped the service names the
// credential it would have used — and a field that is set is held to its rule
// either way. A mobile act is the one OK line whose act uses no credential at
// all: it names the purpose and the caller and no credential and no tier (see
// credentiallessPurpose).
type AuditEvent struct {
	// Run is the run id the service verified (Identity.Run) and Repository is
	// its repository's slug (Identity.Slug). They are empty for a call refused
	// before the run identity was verified, and for a mobile act, which verifies
	// no run identity at all (see credentiallessPurpose) — and they are set
	// together or not at all: a run id without its repository is not a run this
	// service can name. A read mint's line is the one line that carries a
	// repository and no run (see repositoryOnlyPurpose), because the caller who
	// minted — a person or the coordinator — is not a run of this installation
	// and the repository is what the token was for.
	Run        string
	Repository string
	// Job is the Cloud Run job the run reported (Identity.Job — the caller's
	// own claim, which is why it is recorded and decides nothing) and Caller
	// is the service account the service verified (Identity.JobAccount, in the
	// installation's own spelling): "which job called" is the account's answer
	// and not the header's (auth.go's verifyJob), and the two are recorded
	// together because the identity is what carries them — except on a person's
	// or the coordinator's line, which is the one line whose caller is not a
	// job of this installation and therefore carries no job. See callerWithoutJobPurpose.
	Job    string
	Caller string
	// Credential is the credential's NAME, never its value, and Tier is the
	// tier it is of (TierA, TierB or TierC). They are set together or not at
	// all, the rule SetCredentialHeaders and CredentialHeaders already share: a
	// line that named one without the other would be a line this service
	// cannot write, and a reader that guessed at the missing half would be
	// reading an answer the service did not give. The purposes whose credential
	// has no tier are the ones the pair does not hold for — a mint (the App
	// key), a sign and a verify (the review-signing key), none of which is a
	// model credential: each carries a credential and no tier, and a tier on
	// one of them is refused rather than recorded. See credentialWithoutTier.
	// The mobile purposes name neither half, and a line of one that carried
	// either is refused rather than recorded: their act reads no credential, so
	// there is no name to pair with a tier. See credentiallessPurpose.
	Credential string
	Tier       string
	// Purpose is what the credential was issued for (PurposeForward,
	// PurposeProbe, PurposeMint, PurposeReviewSign, PurposeReviewVerify or
	// PurposeBitbucketRead).
	Purpose string
	// Status is what happened: StatusOK, or the refusal's status.
	Status string
	// Slip is the id of the slip the call was admitted under, and Owner is the
	// launcher that asked for the grant — the verified `sub` the record holds
	// (DS1.1). They are set together or not at all, and only on a line about a
	// call the service verified a slip for (DS1.6): a line that named one
	// without the other would be a grant with no one who asked for it, or an
	// owner with no grant.
	//
	// They are filled in by the AUDITOR and not by the caller (Write), because
	// the writers of this service's lines are the code that answers a call
	// (cascade.go) and the code that verified the slip is the code that
	// dispatched it (server.go): the call's own context is where the verified
	// binding travels, so every line written for that call carries it and no
	// line written for another can.
	Slip  string
	Owner string
	// Reason is why a refusal was made: its code and a short sentence, scrubbed and
	// cut to maxAuditReasonRunes. Empty on a line with none, so every line has one shape.
	Reason string
	// Device is the uid of the computer an act was for and Role the role it was
	// answered with. Only the computer purposes carry them, and only their lines
	// have the two fields.
	Device string
	Role   string
}

// Audit completes an event with the identity the service verified: the run,
// its repository, the job the run reported and the account that called are
// taken from the identity and from nowhere else, so a line's "who" is always
// what auth.go verified and never a value a caller typed. It is the way C1.11
// writes a line:
//
//	a.Write(ctx, id.Audit(AuditEvent{Credential: name, Tier: TierA,
//		Purpose: PurposeForward, Status: StatusOK}))
//
// The four fields it sets are set whatever the caller put there, which is the
// point: the fields it does not set are the caller's, and the rules for them
// are checked on the way out either way.
func (id Identity) Audit(ev AuditEvent) AuditEvent {
	ev.Run = id.Run
	ev.Repository = id.Slug
	ev.Job = id.Job
	ev.Caller = id.JobAccount
	return ev
}

// Auditor writes the service's audit lines. It is safe for concurrent use (the
// handler is), and it holds nothing but the handler and the service's
// redaction — the second of which it cannot be built without (NewAuditor).
type Auditor struct {
	h     slog.Handler
	scrub func(string) string
}

// AuditOption configures an Auditor.
type AuditOption func(*Auditor)

// WithAuditScrub arms the auditor with the service's own redaction: f is
// applied to every field of every event before any rule looks at it, so a
// value the service holds is removed here and reaches neither the line nor the
// error a refused line returns. It is redactWriter's rule (F32) at the last
// place a value could land, and C1.11's bundle loader — the one place the
// service reads a credential — is what arms it.
//
// There is no way to leave the auditor unarmed: a nil f sets nothing, and
// NewAuditor refuses an auditor with no scrub. That is the whole point of the
// option — a caller that forgets it does not get an auditor that writes
// values, it gets no auditor, and so it does not issue (D143).
func WithAuditScrub(f func(string) string) AuditOption {
	return func(a *Auditor) {
		if f != nil {
			a.scrub = f
		}
	}
}

// NewAuditor returns the auditor writing to h, armed with the service's own
// redaction. Both are required, and each is refused for its own reason:
//
//   - a nil handler, because an act this service could not audit must not be
//     made (D143), so a caller with nowhere to write does not get an auditor
//     that silently drops lines;
//   - no scrub (WithAuditScrub absent, or given a nil f), because the field
//     rules cannot tell a credential's value from its name: a value is
//     printable ASCII with no space, which is exactly what ValidCredentialName
//     accepts, so an auditor that is not armed writes a value into the line
//     when a caller hands one where a name belongs. Arming is the plan's own
//     answer to that (F32's redactWriter rule, C1.11's loader holding the
//     values and doing the redacting), and an auditor that cannot exist
//     without it is one that cannot leak by a caller's omission.
//
// The parameter is the handler and not a logger, deliberately. A logger is a
// handler plus whatever it was built with — Logger.With and Logger.WithGroup
// apply their attrs and their group to the handler they return — and
// Logger.Handler hands that handler back. So an auditor built from the
// service's own logger would write the service's attrs on every audit line: a
// field the contract does not have, and, under a group, the contract's own
// eight fields nested where a reader does not look for them. Handed the handler
// itself, the auditor writes to that and to nothing else, and the service may
// With its logger as freely as it likes. (A handler that was already wrapped
// with WithAttrs or WithGroup carries those on the line too: no auditor can
// strip what a handler holds, which is why the parameter is the handler the
// logger was built on and not a logger's Handler.)
//
// The set of names the service may issue is not consulted here, and
// deliberately: that set is the bundle's, and the loader that reads it (C1.11)
// is the task that owns the interface to it. This file would be writing
// another task's interface if it took one, and a wrong guess at it would be a
// rule the loader has to work around.
func NewAuditor(h slog.Handler, opts ...AuditOption) (*Auditor, error) {
	if h == nil {
		return nil, errors.New("credsvc: no handler: an act this service could not audit must not be made")
	}
	a := &Auditor{h: h}
	for _, o := range opts {
		o(a)
	}
	if a.scrub == nil {
		return nil, errors.New("credsvc: no redaction: an auditor that is not armed with the service's own redaction can write a credential's value into the line, so an act it would audit must not be made")
	}
	return a, nil
}

// The line's message, and the message an act that could not be recorded leaves
// behind: a reader greps `credsvc: audit` for the service's acts and reads the
// rest of the line as JSON.
const (
	auditMessage        = "credsvc: audit"
	auditRefusedMessage = "credsvc: audit event refused"
)

// The classes a refusal falls into, so a refusal says what kind of thing was
// wrong and not only which field — the class is this file's own text, like the
// field name, and never a value.
const (
	// refusalMissing: the event needs the field and it is empty — the
	// both-or-neither pairs, and the fields an issuance with StatusOK must
	// name.
	refusalMissing = "missing"
	// refusalMalformed: the field is set and is not a value of the shape it
	// holds — a run id that is not a path segment, a job name that is not one,
	// an account that is not an address, a credential name that is not one
	// header value.
	refusalMalformed = "malformed"
	// refusalUnknown: the field is one of a closed set the contract owns and
	// the value is not one of them (a status, a purpose, a tier).
	refusalUnknown = "unknown"
	// refusalUnexpected: the field is set and this kind of event does not carry
	// it — a tier on a mint, whose credential is the App key and not a model
	// credential of the cascade, so there is no tier it could be holding.
	refusalUnexpected = "unexpected"
)

// refusal is why an event was not recorded: the field, and the class of thing
// wrong with it. Both are this file's own text, so a refusal can say what was
// wrong and still never repeat what the field held (the no-echo rule).
type auditRefusal struct {
	field  string
	reason string
}

// Error is the refusal in words. It carries the field and the class and
// nothing the event held, which is what makes it safe to hand back to a caller
// that will log it.
func (r auditRefusal) Error() string {
	return fmt.Sprintf("credsvc: the audit event's %s is %s", r.field, r.reason)
}

// Write records one audited act as one structured line, and returns an error
// if the act could not be recorded — in which case the caller must not go on
// with it (D143: an issuance that cannot be audited is not made).
//
// Every field is written, empty ones included: the line's shape is the
// contract's, so a reader does not have to tell "not known" from "not there".
// The order is the plan's, and every field goes through internal/safetext on
// the way out — a slug, a job name, an account and a credential's name are all
// text another writer chose. The line therefore carries the ESCAPED form of a
// name, which is what an operator reads: a run id with a bidi control in it
// (token.ValidSegment allows one — a bidi control is a format character, not a
// control) is written with that character replaced, so the line reads as the
// terminal shows it rather than handing the control on to whatever reads the
// log. The name in its own spelling is the identity's, and it is not this
// line's to carry.
//
// The slip a call was admitted under is read from the call's own context and
// not from the event (slipBinding, server.go): the code that verifies a slip is
// not the code that answers the call, and every writer of a line for that call
// already holds its context — so the two fields cannot be forgotten by one
// writer and set by another, and a line for a call that carried no slip (or one
// the service refused before it verified the slip) carries neither.
func (a *Auditor) Write(ctx context.Context, ev AuditEvent) error {
	if b, ok := callSlipOf(ctx); ok {
		ev.Slip, ev.Owner = b.id, b.owner
	}
	ev, bad := a.checked(ev)
	if bad.field != "" {
		// One line saying the act was refused, naming the field and the class
		// of thing wrong with it and never what it held (the no-echo rule):
		// both are this file's own text. The caller gets the same two in an
		// error.
		//
		// The refusal is the caller's answer whether or not its line lands —
		// an act this service will not record is not made either way — so the
		// two errors are joined rather than one dropped: a handler that cannot
		// write is not silent.
		return errors.Join(bad, a.line(ctx, slog.LevelWarn, auditRefusedMessage,
			slog.String("field", bad.field),
			slog.String("reason", bad.reason)))
	}
	attrs := []slog.Attr{
		slog.String("run", safetext.OneLine(ev.Run)),
		slog.String("repository", safetext.OneLine(ev.Repository)),
		slog.String("job", safetext.OneLine(ev.Job)),
		slog.String("caller", safetext.OneLine(ev.Caller)),
		slog.String("credential", safetext.OneLine(ev.Credential)),
		slog.String("purpose", safetext.OneLine(ev.Purpose)),
		slog.String("tier", safetext.OneLine(ev.Tier)),
		slog.String("status", safetext.OneLine(ev.Status)),
		slog.String("slip", safetext.OneLine(ev.Slip)),
		slog.String("owner", safetext.OneLine(ev.Owner)),
		slog.String("reason", ev.Reason),
	}
	if computerPurpose(ev.Purpose) {
		attrs = append(attrs, slog.String("device", ev.Device), slog.String("role", ev.Role))
	}
	return a.line(ctx, slog.LevelInfo, auditMessage, attrs...)
}

// line writes one record to the auditor's handler and reports whether it was
// written. It is not Logger.LogAttrs, and that is the point: LogAttrs drops a
// record silently when the handler's level excludes it and returns no error at
// all when the handler fails, so an act this service could not audit would
// look exactly like one it audited. Here the handler is asked whether it
// records the level before anything is built, and its own error is returned,
// so a log that is not recording is a failure the caller cannot mistake for a
// written line (D143).
//
// The record's time is UTC: a log line is read beside lines from other hosts
// and other zones, and a local time in it is a time the reader has to guess
// the zone of.
//
// The handler is used directly, and it is the one the auditor was built with,
// so the line is the contract's fields and nothing else the auditor could have
// brought: a line written through a logger would carry whatever that logger was
// built with (Logger.With, Logger.WithGroup).
func (a *Auditor) line(ctx context.Context, level slog.Level, msg string, attrs ...slog.Attr) error {
	h := a.h
	if !h.Enabled(ctx, level) {
		return fmt.Errorf("credsvc: the audit log does not record at %s: an act this service could not audit must not be made", level)
	}
	r := slog.NewRecord(time.Now().UTC(), level, msg, 0)
	r.AddAttrs(attrs...)
	if err := h.Handle(ctx, r); err != nil {
		return fmt.Errorf("credsvc: the audit line was not written: %w", err)
	}
	return nil
}

// checked holds an event to the rules of its fields, after the scrub has run,
// and returns the first field that is not one this service can record with the
// class of thing wrong with it — never what it held — or a zero refusal for an
// event that can be written.
//
// The classes are read off the rules rather than guessed at: a value of the
// wrong shape is refusalMalformed, a value out of a closed set the contract
// owns is refusalUnknown, a field the event needs and does not have is
// refusalMissing, and a field set on an event whose kind does not carry it is
// refusalUnexpected.
func (a *Auditor) checked(ev AuditEvent) (AuditEvent, auditRefusal) {
	ev = a.redact(ev)
	switch {
	case !ValidStatus(ev.Status):
		return AuditEvent{}, auditRefusal{"status", refusalUnknown}
	case ev.Purpose != "" && !ValidPurpose(ev.Purpose):
		return AuditEvent{}, auditRefusal{"purpose", refusalUnknown}
	case ev.Run != "" && !token.ValidSegment(ev.Run):
		return AuditEvent{}, auditRefusal{"run", refusalMalformed}
	case ev.Repository != "" && !token.ValidSegment(ev.Repository):
		return AuditEvent{}, auditRefusal{"repository", refusalMalformed}
	case repositoryOnlyPurpose(ev.Purpose) && ev.Run != "":
		// The read mint's act names the repository and no run: its caller is a
		// person, who holds no run identity at all, so a run id on this line is
		// a run this service never verified.
		return AuditEvent{}, auditRefusal{"run", refusalUnexpected}
	case repositoryOnlyPurpose(ev.Purpose) && ev.Job != "":
		// For the same reason the line carries no run, it carries no job: the
		// caller minting is not a job of this installation.
		return AuditEvent{}, auditRefusal{"job", refusalUnexpected}
	case credentiallessPurpose(ev.Purpose) && ev.Run != "":
		// A mobile act is a person's and a phone holds no run identity: the
		// service verified an assertion the identity project signed, not a run
		// of this installation, so a run id here names a run it never verified —
		// and the repository the run belongs to is not what the act was for
		// either. The three are refused as unexpected rather than recorded, so a
		// route that filled the event from the wrong identity fails loudly
		// instead of writing a phone's act under a run and a job that never
		// carried it.
		return AuditEvent{}, auditRefusal{"run", refusalUnexpected}
	case credentiallessPurpose(ev.Purpose) && ev.Repository != "":
		return AuditEvent{}, auditRefusal{"repository", refusalUnexpected}
	case credentiallessPurpose(ev.Purpose) && ev.Job != "":
		return AuditEvent{}, auditRefusal{"job", refusalUnexpected}
	case (ev.Run == "") != (ev.Repository == "") && !repositoryOnlyPurpose(ev.Purpose):
		// The identity carries both: a run id without the repository it
		// belongs to is not a run this service can name. The read mint's line is
		// the one exception, and it is narrow: the words above refuse a run id
		// on that line, so what is left here is a repository with no run — the
		// shape a person's own act has.
		return AuditEvent{}, auditRefusal{"run", refusalMissing}
	case ev.Job != "" && !ValidJobName(ev.Job):
		return AuditEvent{}, auditRefusal{"job", refusalMalformed}
	case ev.Caller != "" && !validAccount(ev.Caller):
		return AuditEvent{}, auditRefusal{"caller", refusalMalformed}
	case (ev.Job == "") != (ev.Caller == "") && !callerWithoutJobPurpose(ev.Purpose):
		// The identity carries both, so a line that names one names the other.
		// A person's act — a verifier's, a read mint's, a phone's — is the
		// exception, and it is only about WHO may be recorded: it is not a run
		// in a job of this installation, so its line carries the verified
		// account as the caller and no job — and a job-purpose line that
		// dropped its job is still refused here.
		return AuditEvent{}, auditRefusal{"job", refusalMissing}
	case ev.Credential != "" && !ValidCredentialName(ev.Credential):
		return AuditEvent{}, auditRefusal{"credential", refusalMalformed}
	case credentiallessPurpose(ev.Purpose) && ev.Credential != "":
		// The mobile act reads no credential (credentiallessPurpose), so a name
		// here is a record of a bundle entry this service never read, which a
		// reader would take for a credential the act used. A tier is refused
		// beside it for the same reason: nothing assigned one.
		return AuditEvent{}, auditRefusal{"credential", refusalUnexpected}
	case credentiallessPurpose(ev.Purpose) && ev.Tier != "":
		return AuditEvent{}, auditRefusal{"tier", refusalUnexpected}
	case credentialWithoutTier(ev.Purpose) && ev.Tier != "":
		// The credential a mint names (the App key) and the one a sign line
		// names (the review-signing key) are not model credentials of the
		// cascade and have no tier, so a tier here is one this service never
		// assigned: the line would be recording a fact the service does not
		// have, and those two acts would be auditable only by writing one.
		return AuditEvent{}, auditRefusal{"tier", refusalUnexpected}
	case !credentialWithoutTier(ev.Purpose) && (ev.Credential == "") != (ev.Tier == ""):
		// The both-or-neither rule the wire already keeps (SetCredentialHeaders,
		// CredentialHeaders): a line naming one without the other is not one
		// this service writes, and a reader that guessed the missing half
		// would be reading an answer the service did not give. A mint and a
		// sign are the purposes it does not hold for, because their credential
		// has no tier to pair with the name — which is why the tier is refused
		// above rather than required here.
		return AuditEvent{}, auditRefusal{"credential", refusalMissing}
	case ev.Tier != "" && !ValidTier(ev.Tier):
		return AuditEvent{}, auditRefusal{"tier", refusalUnknown}
	case ev.Slip != "" && !printableHeaderValue(ev.Slip, maxSlipIDBytes):
		// A slip id is what this service mints and reads back (DS1.1): one
		// header value, at most maxSlipIDBytes of it. The value is never a
		// caller's text — it comes off a record this service wrote — so this is
		// a shape check on the service's own value rather than a fence.
		return AuditEvent{}, auditRefusal{"slip", refusalMalformed}
	case ev.Owner != "" && !validSlipOwner(ev.Owner):
		return AuditEvent{}, auditRefusal{"owner", refusalMalformed}
	case (ev.Slip == "") != (ev.Owner == ""):
		// The pair is one fact: the grant and the launcher that asked for it.
		// A line that named one without the other would be a grant nobody
		// asked for, and a reader would take the missing half for a call the
		// service served without one.
		return AuditEvent{}, auditRefusal{"slip", refusalMissing}
	case (ev.Device != "" || ev.Role != "") && !computerPurpose(ev.Purpose):
		return AuditEvent{}, auditRefusal{"device", refusalUnexpected}
	case ev.Device != "" && !token.ValidDeviceUID(ev.Device):
		return AuditEvent{}, auditRefusal{"device", refusalMalformed}
	case ev.Role != "" && !access.Role(ev.Role).Valid():
		return AuditEvent{}, auditRefusal{"role", refusalUnknown}
	}
	// A line that says a credential was used names the whole act; a refusal
	// carries only what was known when it was refused. A person's or the
	// coordinator's act is the exception: it holds no run identity and is not a job of this
	// installation, so its OK line states the purpose and the credential the
	// answer was computed with and no run and no job — and a read mint's states
	// the repository the token was minted for into the bargain, which is the
	// only thing on that line that says what the mint was for. A run's line — a
	// sign's, a mint's, a model call's — is unchanged, and the run identity's
	// own rule (a Run with no Repository is refused above) is untouched.
	//
	// A credentialless act — a mobile one, or the workspace's own grant — is the
	// second and narrower exception, and it is about the CREDENTIAL rather than
	// about the who: it is a caller's act like a verifier's (so the run and the
	// job are not demanded of it), and it is one that touches no credential at
	// all (credentiallessPurpose), so its line names none. Every other purpose's
	// OK line still has to say which credential it used, and a credentialless
	// line that named one would have been refused above, before this branch was
	// reached.
	//
	// The credential is the ONE thing such a line gives up: the caller is not,
	// because it is the whole of what the line says about whose act it records.
	// A run's who is its run identity and a repository's is its repository, but a
	// phone is neither and a grant's launcher holds no run identity yet, so such
	// a line with no caller would record that a session was paired, refreshed,
	// restored or revoked, or that a slip was granted, and nothing at all about
	// whose.
	if ev.Status == StatusOK {
		person := callerWithoutJobPurpose(ev.Purpose)
		switch {
		case ev.Purpose == "":
			return AuditEvent{}, auditRefusal{"purpose", refusalMissing}
		case ev.Caller == "" && credentiallessPurpose(ev.Purpose):
			return AuditEvent{}, auditRefusal{"caller", refusalMissing}
		case ev.Run == "" && !person:
			return AuditEvent{}, auditRefusal{"run", refusalMissing}
		case ev.Job == "" && !person:
			return AuditEvent{}, auditRefusal{"job", refusalMissing}
		case repositoryOnlyPurpose(ev.Purpose) && ev.Repository == "" && ev.Purpose != PurposePersonCheck && ev.Purpose != PurposePersonProjects:
			// (A check names a repository only when it asked about one.)
			// A read mint is for one repository (G11), so a line that names
			// none records a token issued for nothing.
			return AuditEvent{}, auditRefusal{"repository", refusalMissing}
		case ev.Credential == "" && !credentiallessPurpose(ev.Purpose) && ev.Purpose != PurposeFollowUpTrust:
			// (A trust answer uses none, and unlike a credentialless act it names
			// its run and job.)
			return AuditEvent{}, auditRefusal{"credential", refusalMissing}
		}
	}
	return ev, auditRefusal{}
}

// redact applies the service's own redaction to every field before any rule
// looks at one, so a value the service holds reaches neither the line nor the
// error a refused line returns (redactWriter's rule, F32). The scrub is never
// nil — NewAuditor refuses an auditor that was not armed with one.
func (a *Auditor) redact(ev AuditEvent) AuditEvent {
	ev.Run = a.scrub(ev.Run)
	ev.Repository = a.scrub(ev.Repository)
	ev.Job = a.scrub(ev.Job)
	ev.Caller = a.scrub(ev.Caller)
	ev.Credential = a.scrub(ev.Credential)
	ev.Tier = a.scrub(ev.Tier)
	ev.Purpose = a.scrub(ev.Purpose)
	ev.Status = a.scrub(ev.Status)
	ev.Slip = a.scrub(ev.Slip)
	ev.Owner = a.scrub(ev.Owner)
	ev.Device = a.scrub(ev.Device)
	ev.Role = a.scrub(ev.Role)
	ev.Reason = safetext.OneLine(a.scrub(ev.Reason))
	if r := []rune(ev.Reason); len(r) > maxAuditReasonRunes {
		ev.Reason = string(r[:maxAuditReasonRunes-1]) + "…"
	}
	return ev
}

// validSlipOwner reports whether s is the owner a slip records: the launcher's
// own `sub`, digits only and at most maxLauncherSubDigits of them. It is
// gateway.ValidCredentialOwner — the one definition of the rule, in the package
// both ends of the wire can see — kept as a name here because the value a line
// carries is the one this service wrote into the record, never a caller's text,
// and a field of a line is held to its rule whatever its provenance.
// TestSlipOwnerIsTheLauncherRule keeps this name and auth.go's launcherSub from
// drifting.
func validSlipOwner(s string) bool { return gateway.ValidCredentialOwner(s) }

// validAccount reports whether s is an account this line may name: the
// printable-ASCII address rule auth.go holds the installation's configured job
// accounts to, and the rule a presented claim is matched by. A "caller" that
// could not be one of those accounts is refused rather than recorded as if it
// had been verified.
func validAccount(s string) bool {
	_, ok := foldEmail(s)
	return ok
}
