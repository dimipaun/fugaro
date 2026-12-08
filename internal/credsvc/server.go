package credsvc

// The service's own HTTP surface (C1.11): the two Anthropic paths a run's
// gateway calls, the identity it verifies them with, and the answer it gives.
//
// It has no admin surface at all (D143): no route reads a mark, clears one,
// sets a switch or lists an account, because every one of those is the
// operator's and lives in internal/cli (C1.21). What is not routed cannot be
// reached by a caller who is not an operator, which is a stronger guarantee
// than a route that checks.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/secretname"
	"github.com/dimipaun/fugaro/internal/task"
)

// The two Anthropic paths the service serves, spelled as Anthropic spells them:
// the in-runner gateway forwards a run's request here instead of to
// api.anthropic.com, so the path is the one the SDK built. The mint's and the
// sign route's paths are this service's own contract and are declared beside
// the routes themselves (github.go, verdict.go).
const (
	MessagesPath    = "/v1/messages"
	CountTokensPath = "/v1/messages/count_tokens"
	// SignPath is the path a review run signs its artifact's digest on
	// (C3.9e). It is not an Anthropic path: the request and the answer are
	// this service's own contract.
	SignPath = "/v1/review/sign"
	// VerifyPath is the path a coordinator asks whether a verdict's signature
	// is one this service made (C3.9f). It is the sign route's counterpart and
	// is served to a caller class of its own: a verifier holds no run identity,
	// so this path is answered ahead of the shared request parse that every
	// other route is read by (ServeHTTP).
	VerifyPath = "/v1/review/verify"
)

// routeAct is the ONE rule for the two facts an audit line carries about the
// call rather than about what the service did with it: the purpose the call
// asked for, and the credential name a line for it may carry (C1.13).
//
// It exists so the rule is written once. The routes are four acts of the
// service — a proxied model call (C1.11), a mint (C2.1), a signature over a
// review run's digest (C3.9e) and an answer about one (C3.9f) — and every
// refusal a route answers has to be
// recorded as the act the run asked for and not as the branch it was answered
// in, whether that refusal is taken before the route is branched on (the
// binding and the stop switches in ServeHTTP) or inside the route's own code
// (the mint's own refusals, github.go's refuseMint and auditMint). Two
// spellings of one rule is how they drift: a mint's refusals named the App key
// while the stop-switch refusal named nothing until this rule replaced both.
//
// The credential answers for the mint because the App key is what the endpoint
// issues from: it is the endpoint's own name for it and not something read out
// of the bundle, so it is known before the bundle is read and after it alike,
// and a mint's line that named no credential would be a mint an operator
// cannot account for. A model call's line names none here, and so do a sign's
// and a verify's: which credential a model call used, or would have used, is the
// cascade's answer and not the route's, and a sign or a verify line's credential
// is an account's review-signing key — a name the route cannot read off a path,
// because it is the CALLER'S account (a sign's) or the account the caller NAMED
// (a verify's). Either way a refusal taken before one was chosen has no name to
// carry.
func routeAct(path string) (purpose, credential string) {
	switch path {
	case MintPath:
		return PurposeMint, config.GitHubAppKeySecret
	case ContextTokenPath:
		// The context mint issues from the SAME credential the mint does — the
		// App key in the bundle — and names it here for the mint's reason: it is
		// the endpoint's own name for what it signs with, known before the
		// bundle is read and after it alike. The purpose is what tells the two
		// acts apart (C5b, D613): a run's reach beyond its own repository is not
		// its mint, even though both are signed with the one key, and an
		// operator greps the purpose to see which of the two a run made.
		return PurposeContextToken, config.GitHubAppKeySecret
	case VerifyPath:
		// A verify line's credential is the named account's review-signing key
		// — the key the answer was computed with — and, like the sign route's,
		// that name is not in the path. The handler fills it in once the
		// bundle has it; a refusal answered before then carries none.
		return PurposeReviewVerify, ""
	case BitbucketReadPath:
		// The read mint's credential is the read consumer, which is the
		// endpoint's own name for what it issues from and not a value read out
		// of the bundle (BB4, B1): a line for it is written before the bundle is
		// read and after it alike, and an operator reading one can tell a read
		// mint from the App key's mint without a second field.
		return PurposeBitbucketRead, BitbucketReadConsumerSecret
	case GitHubReadPath:
		// The GitHub read mint issues from the SAME credential a mint does —
		// the App key in the bundle — and names it here for the same reason: it
		// is the endpoint's own name for what it signs with, known before the
		// bundle is read and after it alike. The purpose is what tells the two
		// acts apart, and it is the field an operator greps: a person's read is
		// not a run's mint even though both are signed with the one key.
		return PurposeGitHubRead, config.GitHubAppKeySecret
	case MergeMintPath:
		// The merge mint issues from the SAME credential the two mints above
		// issue from — the App key in the bundle — and names it here for their
		// reason: it is the endpoint's own name for what it signs with, known
		// before the bundle is read and after it alike. The purpose is what tells
		// the three acts apart (E16, D2049): a daemon's merge token is not a
		// run's mint and not a person's read, even though all three are signed
		// with the one key.
		return PurposeMergeMint, config.GitHubAppKeySecret
	case LabelPath:
		// The label route issues from the SAME credential the three routes above
		// issue from — the App key in the bundle, which is what the service signs
		// the token it performs the label act with — and names it here for their
		// reason: it is the endpoint's own name for what it signs with, known
		// before the bundle is read and after it alike. The purpose is what tells
		// the four acts apart (D2439): a daemon's label call is not a merge, a
		// run's mint or a person's read, even though all four are signed with the
		// one key.
		return PurposeLabel, config.GitHubAppKeySecret
	case IssuePath:
		// The issue route issues from the same credential the four routes above
		// issue from — the App key, which is what the service signs the token it
		// performs the issue act with — and names it here for their reason. The
		// label route's credential NAME is the whole of it here and not the
		// label route's TOKEN: this route mints its own set (`issues: write`,
		// D2718), and it is the purpose that tells the two daemon acts apart
		// (D2718): a daemon's issue call is not its label call even though both
		// are signed with the one key. This route has one host, so the credential
		// is its own answer for every line of it and never the read consumer's,
		// which the label route names for the one act a Bitbucket repository
		// answers.
		return PurposeIssue, config.GitHubAppKeySecret
	case SlipPath:
		// A grant's line names the launcher and no credential: the act is a
		// request for a run's grant and not an issuance, so there is no name of
		// a credential it could carry — the slip it writes holds names, and
		// which of them a run is later served is another route's answer
		// (DS1.6). Like the verify and read-mint purposes, its line is written
		// for a caller that is not a run of this installation at all
		// (callerWithoutJobPurpose).
		return PurposeSlipGrant, ""
	case runstore.PausePath:
		// The pause's line is a run's own report that it has saved, and it names
		// no credential for the grant's reason: the act records the pause the
		// service decided and issues nothing. Its line is written for a job of
		// this installation (callerWithoutJobPurpose).
		return PurposePause, ""
	case PauseResumePath:
		// A resume's line is a launcher's own act about a run it launched
		// (the cancel route's mirror, D3197), and it names no credential for
		// the designation's reason: it asks for the resumed run's grant, and
		// which of the names that grant holds a call is served is another
		// route's answer (DS1.6). It is the launcher class's route, answered
		// ahead of the shared parse, and its line carries the paused run and
		// the repository it continues and no job (callerWithoutJobPurpose).
		return PurposePauseResume, ""
	case PauseCancelPath:
		// A cancel's line is a launcher's own act about a run it launched
		// (PR10, D3197), and it names no credential for the designation's
		// reason: it sets a mark and touches no bundle entry, so there is no
		// name of one for the line to carry. It is the launcher class's route,
		// answered ahead of the shared parse, and its line carries the run and
		// the repository the cancel is about and no job
		// (callerWithoutJobPurpose).
		return PurposePauseCancel, ""
	case SlipClaimPath:
		// A claim's line is an ordinary job-class one and names no credential,
		// for the grant's reason: the claim answers a claim secret and issues
		// no credential of the cascade, so there is no name to pair with a
		// tier — and naming one would be recording a fact the route does not
		// have.
		return PurposeSlipClaim, ""
	case PoolDesignatePath:
		// A designation's line is the grant's own shape (PL4): the launcher's
		// act, writing a record of names — the principal, the project and the
		// pool — and issuing no credential at all, so there is no name of one
		// for the line to carry (credentiallessPurpose, callerWithoutJobPurpose).
		return PurposePoolDesignate, ""
	case PersonalPoolPath, PersonalPoolGetPath:
		// A personal pool's two routes are the designation's own shape one step
		// further (PL9): the launcher's act, writing or reading a record of
		// names — the person, the project, the pool and the member NAMES — and
		// touching no credential at all, so there is no name of one for the line
		// to carry. The two are answered under the designation's own purpose for
		// the same reason: one class of caller, one shape of act, and a record of
		// names either way.
		return PurposePoolDesignate, ""
	case WorkflowSecretsPath:
		// The workflow-secrets route's credential is the CONTAINER the value
		// was read from, and THAT NAME IS NOT IN THE PATH: it is the record's
		// answer for the variable the call names (workflowsecrets.go), which
		// the route reads once the record is in hand — so the route names the
		// purpose and leaves the credential to the handler, exactly as the sign
		// route leaves its account's key. A refusal answered before the record
		// was read has no container to name and so carries none.
		return PurposeWorkflowSecret, ""
	case StorageTokenPath:
		// A run's own line names the BUCKET the service cut the account's
		// token down to — the endpoint's own name for what it issues from, the
		// way a mint's line names the App key. The name is not in the path: it
		// is the deployment's (Config.RunsBucket, which the container carries),
		// so the rule names neither and is read here as an empty credential:
		// every refusal answered above the handler — the binding, the stop
		// switches — has no bucket in hand, and an empty credential on a
		// refused line is admissible (checked). The handler fills the bucket in
		// on every line it writes, the build route's own shape (build.go).
		return PurposeStorageToken, ""
	case SignPath:
		// The sign route's credential is the account's review-signing key
		// (verdict.go), and THAT NAME IS NOT IN THE PATH: it is the caller's
		// account, which the pairing resolves, so the route names the purpose
		// and leaves the credential to the handler — which fills it in from
		// the account once the key is in hand, the same way the cascade fills
		// in a model call's. A refusal answered before the handler has no
		// account to name and so carries none.
		return PurposeReviewSign, ""
	case BuildTokenPath:
		// A build's line names one of TWO purposes, and which one is the
		// PROVIDER's answer — and the provider is in the body: a GitHub build is
		// answered a token (PurposeBuildToken, the App key as its credential)
		// and a Bitbucket build a proxy grant (PurposeBuildGrant, no credential
		// at all — R6, D2302). This rule cannot read the provider off the path.
		//
		// What it names is therefore the route's OWN act — the credential this
		// endpoint exists to issue — and that is the fact a line written for a
		// refusal answered BEFORE the body was read has: the caller's class and
		// the run-identity headers, which is the whole of the gate ahead of the
		// read. The credential stays empty for the sign route's and the
		// workflow-secrets route's reason: which key the act issues from is the
		// provider's answer too, and the handler fills it in once it has read
		// the call. An empty credential on a refused line is admissible
		// (checked), and the two purposes are the only ones a build's line
		// carries.
		return PurposeBuildToken, ""
	case BuildCredentialsPath:
		// A repository's build asks for its credentials under ONE purpose, and
		// the credential that purpose's line names is the GIT credential the
		// provider's answer selected — the App key for a GitHub repository, the
		// bundle's bitbucket-token for a Bitbucket one (B4.3). This rule cannot
		// read the provider off the path, and here it does not have to wait for
		// the body either: the provider is the CALLER's own row (the class list
		// the route verifies against), so it is known the moment the caller is,
		// which is before any refusal that writes a line. The handler fills it
		// in there (build.go) and names it on every line it writes, the way the
		// proxy route names the bundle's token on every line of its own.
		return PurposeBuild, ""
	}
	if strings.HasPrefix(path, BitbucketProxyPrefix) {
		// The Bitbucket proxy route (B1.5), and the ONE route whose two facts
		// this rule cannot read off the path. Which of the two purposes the
		// call asked for — git or the Bitbucket API — is the classification's
		// answer (internal/gitproxy's Classify, the one reading of a path this
		// service has), and a rule that guessed between them from the segments
		// would be a second reading of a path, which is exactly what this
		// design refuses everywhere else (G13). The credential is the bundle's
		// Bitbucket token whichever way it goes, so it is known here and the
		// route's handler names it on every line it writes.
		//
		// What is left for the refusals answered ABOVE the classification —
		// the binding of the two identities and the operator's stop switches —
		// is therefore no purpose and no credential: the service had not yet
		// decided what the call was, and a line that named one of the two would
		// be recording a fact it did not have.
		return "", ""
	}
	return PurposeForward, ""
}

// servedRoute reports whether this service serves the call at all: the paths
// that are this service's own contract, and the run's Bitbucket traffic under
// its prefix (B1.5). A call it does not serve is a 404 and nothing else, which
// is how D143's "no admin surface" is kept — a route that does not exist cannot
// be reached by a caller who is not an operator.
//
// The methods are part of the rule and not a blanket, and they are the methods
// the calls under those paths actually use: POST for every path of this
// service's own contract (each of them a body-carrying call), and GET, POST and
// PUT under the prefix. The three are what the classified calls need — git's
// info/refs GET and its two POSTs, and the REST allow-list's GETs, its create
// and comment POSTs and its update PUT (G4 allows "update", and
// bitbucket.Provider's own ApplyReady and EnsurePR send it) — and nothing else
// is admitted, so a DELETE, a PATCH or a HEAD under the prefix is a route this
// service does not have.
//
// What a method is worth is decided once: the classification refuses a method a
// call does not take (call_not_allowed), so this gate is only about which
// requests have a route at all, and the two do not disagree — the prefix admits
// every method the classifier can name and no other.
func servedRoute(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, BitbucketProxyPrefix) {
		switch r.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut:
			return true
		}
		return false
	}
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case MessagesPath, CountTokensPath, ProviderRoutePath, ProviderCountTokensPath, MintPath, ContextTokenPath, SignPath, VerifyPath, BitbucketReadPath, GitHubReadPath, MergeMintPath, LabelPath, IssuePath, SlipPath, SlipClaimPath, PoolDesignatePath, PersonalPoolPath, PersonalPoolGetPath, WorkflowSecretsPath, StorageTokenPath, BuildTokenPath, BuildCredentialsPath, runstore.PausePath, PauseCancelPath, PauseResumePath, PauseRequestPath:
		return true
	// The six identity routes (C1, R2): a run's identity is issued here, with
	// every one of them answered ahead of the shared parse below. The
	// registration (BR17) is the sixth: the launcher's second call, made after
	// the create returned and before the run claims.
	case identitywire.TicketPath, identitywire.ClaimPath, identitywire.PairingPath, identitywire.DevicePath, identitywire.ProbePath, identitywire.JobPath:
		return true
	}
	return false
}

// JobAccount is one job service account and the repository whose runs are
// launched as it. It is the binding the service checks a run token against
// (review finding N1): a run token names a repository slug, a job token names
// the service account it was minted for, and only a pair that a deployment
// published together is one run.
//
// Repo is the canonical repository name (projectpolicy.Canonical) the
// account's runs belong to. It is what the tier-A admission is checked
// against, because the published policy speaks canonical names and the run
// token speaks a slug.
type JobAccount struct {
	Email string
	Slug  string
	Repo  string
	// Workflow is the workflow whose job runs as this account, as the
	// deployment spells it (RepoJob.Workflow). It is what the workflow-secrets
	// route serves a call by where the run's own identity carries no claim set
	// (B3.2, G19, RS6): one repository has one job account per workflow, the
	// account is the job (nothing about the caller decides its class), and a
	// release N launcher's identity names no workflow, so the account says
	// WHICH workflow's secrets that call is served — never X-Fugaro-Run-Job,
	// which is text the caller writes. A profile job's run names its workflow
	// in the run-scope claim instead and holds no row here. A row with no
	// workflow is a row this build cannot derive (JobAccountsFor refuses one)
	// and is served no workflow secret at all: the record holds no empty
	// workflow name (creds.PutWorkflowSecrets refuses one), so such a row is
	// refused by the record rather than by a check here.
	Workflow string
}

// SharedJobAccount is one shared project job's service account and the profile
// whose runs are launched as it: the binding a shared coding caller's run
// identity is held to (C3.9's coding half, D2078, G21).
//
// Profile is the policy's own name for the profile the job was deployed over
// (internal/infra/projectjobs.go deploys one job per (profile, provider,
// account) of the published policy). It is what the call's admission is read
// through: the repositories the call is bound to are this profile's, and the
// accounts it may be served by are the ones the profile names.
//
// Repos are those repositories, as the published policy spells them
// (projectpolicy.ProfileAllowRepos: the profile's own allow_repos, the
// project's when the profile names none), so the canonical repository a run
// identity resolves to is checked against the same patterns every other
// admission of this service is. A row with no Repos admits no repository: a
// profile that enrolls none is a profile whose callers are refused, and the
// refusal is the fail-closed answer and not a row that could never be
// deployed.
type SharedJobAccount struct {
	Email   string
	Profile string
	Repos   []string
}

// RepoJob is one repository's job service account, as the deployment knows
// it. It is the input of JobAccountsFor, which turns a deployment's shape into
// the flat table the service reads.
type RepoJob struct {
	// Repo is the repository, spelled as the operator spells it ("acme/app");
	// JobAccountsFor canonicalises it.
	Repo string
	// Workflow is the workflow whose job runs as this account. A repository
	// has one job per workflow, each with its own service account.
	Workflow string
}

// JobAccountsFor builds the binding table for an installation's
// per-repository jobs: every repository's every workflow's job service
// account, paired with the repository whose runs are launched as it.
//
// The account's ID is derived from the slug and the workflow
// (gcp.ServiceAccountID), which is the one derivation the deployer uses to
// create the account, and the slug is derived from the provider and the
// repository (task.Slug), which is the one derivation the runner uses to name
// a run's nodes — so the slug in this table is the slug a run token carries
// and not a second spelling of it. Both derivations happen here rather than
// being taken as arguments, because a table an operator typed is a table that
// can disagree with the accounts that exist.
//
// A repository's BUILD account is deliberately not in this table: it is a
// caller of the build-credentials route alone and never of a run route, and its
// binding is its own row (RepoBuildAccount), which names a repository and no
// workflow and is read by VerifyRepoBuild and by nothing here. A caller whose
// email is in no row is refused, so an installation that passes nothing here
// serves nobody (NewServer refuses the empty table).
func JobAccountsFor(fugaroProject, gcpProject, provider string, jobs []RepoJob) ([]JobAccount, error) {
	out := make([]JobAccount, 0, len(jobs))
	for _, j := range jobs {
		if j.Workflow == "" {
			return nil, fmt.Errorf("credsvc: job accounts for %q: a job with no workflow", j.Repo)
		}
		slug, err := task.Slug(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: job accounts for %q: %w", j.Repo, err)
		}
		canonical, err := projectpolicy.Canonical(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: job accounts for %q: %w", j.Repo, err)
		}
		out = append(out, JobAccount{
			Email:    serviceAccountEmail(gcp.ServiceAccountID(slug, j.Workflow), gcpProject),
			Slug:     slug,
			Repo:     canonical,
			Workflow: j.Workflow,
		})
	}
	return out, nil
}

// RepoBuildAccount is one REPOSITORY's build service account and the binding
// that account is (B4.3, R5, D2076, D2077): the account a repository's image
// build and daily check run as, and the one repository whose credentials it is
// served.
//
// It is the caller class of the build-credentials route and of nothing else,
// and it is the whole of that route's admission: a call presents a Google ID
// token, the verified email claim is looked up here, and the row it lands on is
// the repository, the slug and the provider the call is answered about. No
// field of the call can reach any of the three (G20).
//
// It is not JobAccount, and the difference is the point rather than a shape: a
// job account names a workflow and is a run's, while a build account names a
// repository and runs the build that bakes it. The two are different accounts
// of different derivations (gcp.ServiceAccountID against
// gcp.BuildServiceAccountID), and a service that read one as the other would
// serve a build a run's credentials.
type RepoBuildAccount struct {
	// Email is the service account's address, as a Google ID token's verified
	// email claim spells it.
	Email string
	// Slug is the repository's slug (task.Slug): the key a run's nodes are
	// written under, the key the workflow-secrets record is written under
	// (creds.PathWorkflowSecrets), and what every audit line of this service is
	// keyed by.
	Slug string
	// Repo is the canonical repository name (projectpolicy.Canonical) the
	// published policy speaks.
	Repo string
	// Provider is the provider the repository is held at (gitprov.KindGitHub
	// or gitprov.KindBitbucket). It is the DEPLOYMENT's answer and never a
	// call's: which credential the route issues from and which host its answer
	// names are decided by it, so a caller that could name its own provider
	// would be choosing what it is served.
	Provider string
}

// RepoBuildAccountsFor computes the rows of an installation's repositories'
// builds: one per repository, derived exactly as the repository root deploys
// them (gcp.BuildServiceAccountID over task.Slug, the two functions the
// deployer and the launcher share), each bound to the one repository it bakes
// and to the provider it is held at.
//
// Its input is the same per-provider job list JobAccountsFor takes, and that is
// deliberate: a repository's build exists exactly where its jobs do, so the
// repositories this table names are the repositories the deployment holds and
// not a second list an operator could let drift. Two jobs of one repository
// (one per workflow) yield ONE row: the build account is per repository and
// carries no workflow, which is what makes it a build's and not a job's.
//
// TestBuildAccountsAreTheNamesTheRepoRootDeploys builds one installation both
// ways and requires the two sets to be equal, which is what makes the claim a
// test rather than a comment.
func RepoBuildAccountsFor(gcpProject, provider string, jobs []RepoJob) ([]RepoBuildAccount, error) {
	seen := make(map[string]bool, len(jobs))
	out := make([]RepoBuildAccount, 0, len(jobs))
	for _, j := range jobs {
		slug, err := task.Slug(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: build accounts for %q: %w", j.Repo, err)
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		canonical, err := projectpolicy.Canonical(provider, j.Repo)
		if err != nil {
			return nil, fmt.Errorf("credsvc: build accounts for %q: %w", j.Repo, err)
		}
		out = append(out, RepoBuildAccount{
			Email:    serviceAccountEmail(gcp.BuildServiceAccountID(slug), gcpProject),
			Slug:     slug,
			Repo:     canonical,
			Provider: provider,
		})
	}
	return out, nil
}

// SharedJobAccountsFor computes the rows of the installation's shared project
// jobs: one per (profile, provider, account) the policy publishes, derived
// exactly as internal/infra/projectjobs.go deploys them
// (gcp.ProjectServiceAccountID over config.ProjectJobAccounts' axis, the two
// functions the deployer, the launcher and the runner share), each bound to the
// profile it serves and to the repositories that profile admits. It is the
// class C1.10's verifier answers a shared coding caller as (C3.9's coding half,
// D2078), and it is computed from the policy rather than from a list, so the
// accounts the service admits are the accounts the deployer created and not a
// second list that can drift.
// TestSharedJobAccountsAreTheNamesProjectJobsDeploys builds one installation
// both ways and requires the two sets to be equal, which is what makes the
// claim a test rather than a comment.
//
// The account's ID is the profile's own triple and holds no Fugaro project
// name: a project job's service account is named after the job it runs, which
// is what makes it the signal a caller cannot forge (the account a run is in
// is the account Cloud Run minted its ID token for). The email's domain is the
// GCP project, which is the only place the installation's name enters.
//
// A policy that publishes no profile yields nothing: an installation with no
// shared job has no row, and the class is then one no caller belongs to.
//
// A revision does not call this at start-up: reading the published policy there
// is the dependency on installation state D143 forbids (internal/cli's
// credentialsServiceConfig builds its rows from its own environment, and
// SharedJobAccountFor is the derivation that side shares with this one).
func SharedJobAccountsFor(p *projectpolicy.Policy, gcpProject string) []SharedJobAccount {
	if p == nil {
		return nil
	}
	var out []SharedJobAccount
	for _, name := range p.ProfileNames() {
		pr, err := p.ProfileFor(name)
		if err != nil {
			// A profile the policy itself cannot read is not a shared job's
			// account. Decode refuses one, so this is unreachable through a
			// published node, and a reader that cannot be given a bad profile
			// must not invent an account name from it.
			continue
		}
		// The profile's own list, and never the profile's list alone: what a
		// caller of this row is bound to is the repositories the profile
		// serves, and ProfileAllowRepos is the policy's own answer to that
		// (the project's list when the profile names none, so a profile that
		// names none is not a profile that admits everything).
		repos, err := p.ProfileAllowRepos(name)
		if err != nil {
			continue
		}
		for _, account := range config.ProjectJobAccounts(pr.JobProfile) {
			out = append(out, SharedJobAccountFor(name, pr.Provider, account, repos, gcpProject))
		}
	}
	slices.SortFunc(out, func(a, b SharedJobAccount) int { return cmp.Compare(a.Email, b.Email) })
	return slices.CompactFunc(out, func(a, b SharedJobAccount) bool { return a.Email == b.Email })
}

// SharedJobAccountFor derives ONE shared job's row from the profile, the
// provider and the account its job and its service account were deployed over
// (gcp.ProjectServiceAccountID, the same derivation the deployer makes), with
// the repositories that profile serves.
//
// It is the one spelling of these rows both sides use — SharedJobAccountsFor
// builds every row of a published policy with it, and a deployment that cannot
// read that policy at start-up (D143) derives its own rows with it — so a
// service's rows and the policy's rows cannot disagree about an account's name.
// account is the axis's own spelling, in which the empty string is the
// profile's no-account job, exactly as config.ProjectJobAccounts produces it
// (ReviewVariantAccount is NOT applied here: this class's job is the coding
// one, which the axis spells as it is).
func SharedJobAccountFor(profile, provider, account string, repos []string, gcpProject string) SharedJobAccount {
	return SharedJobAccount{
		Email:   serviceAccountEmail(gcp.ProjectServiceAccountID(profile, provider, account), gcpProject),
		Profile: profile,
		Repos:   slices.Clone(repos),
	}
}

// serviceAccountEmail is a service account ID as the email a Google ID token
// names it by.
func serviceAccountEmail(id, gcpProject string) string {
	return id + "@" + gcpProject + ".iam.gserviceaccount.com"
}

// Config is everything one service needs. Everything but Log and Now is
// required, and NewServer refuses a configuration that is missing one: a
// service that starts without a verifier, a bundle or a policy is a service
// that answers every call with something, and none of those somethings is
// what its caller must be told.
type Config struct {
	// Auth verifies the two identities a call carries (C1.10).
	Auth Verifier
	// Bundles loads the one bundle secret (C1.10's Q6 answer).
	Bundles *BundleLoader
	// Policy reads the published policy: the shared node and a repository's
	// own (C1.2).
	Policy PolicyReader
	// Selector chooses the Bitbucket token one proxied call is served with
	// (T8, D2355). It is the contract's Selector (internal/bbtokens), and the
	// proxy asks it only after Decide admitted the call and with the one
	// policy-and-bundle snapshot the decision itself used.
	//
	// nil leaves the store to NewServer, which builds the real one over the
	// configured State and this service's client (I1) whenever that state can
	// keep a Bitbucket token's status. A deployment therefore sets nothing
	// here; a test sets its own to decide what the selection answers.
	//
	// nil on a service whose state CANNOT keep a token's status is a service
	// served by the bundle's legacy bitbucket-token entry alone: an
	// installation that never stored a typed token, whose behaviour is what it
	// was before this work (R3). It is a field of the deployment and not of the
	// request: no caller, no record and no policy can set it.
	Selector bbtokens.Selector
	// State is the cascade's shared state under creds/.
	State creds.CascadeState
	// Kills reads the operator's two stop switches.
	Kills KillReader
	// DB is the one database write the service makes outside the cascade: the
	// removal of an ended run's placement (the N4 cleanup). It is separate from
	// State because it is not a selection's business — creds.CascadeState has no
	// delete, deliberately, so that no selection can drop another call's mark.
	DB Patcher
	// Probes is the conditional write the probe's one-probe-at-a-time lease
	// needs (C1.12). It is separate from DB for the same reason DB is separate
	// from State: it is a different node and a different fact — a claim on
	// probing a credential, which lapses on its own and is never deleted.
	// *rtdb.Client is one.
	Probes ProbeLeases
	// Slips is the grant a launcher asks for and the claim a run makes once
	// (DS1.1, DS1.3): its own node, its own lifetime and its own store, which
	// is why it is neither State's nor DB's business — a slip is written before
	// a run exists and read on every call the run makes, and no selection has
	// anything to say about it. *creds.RTDBStore is one.
	//
	// It is required at construction, like State and Probes and for a stronger
	// reason than either: a service that cannot write a slip cannot grant a run
	// its credentials at all, so it is not a service this build starts.
	Slips creds.SlipStore
	// BaseURL is this service's own URL, scheme and host with no trailing
	// slash: what a build's Bitbucket grant points the build's git at
	// (buildtoken.go, B1). It is the deployment's value — the same one
	// AuthConfig.Audience is built from (internal/cli/credentials_serve.go) —
	// and never the request's Host header, which is the caller's own text: a
	// grant URL built from it would send a build's clone wherever its caller
	// said.
	//
	// It may be empty, and an empty one is a service that answers no Bitbucket
	// build: the route refuses the Bitbucket half rather than answering a grant
	// that names no proxy. It is not required at construction because an
	// installation whose repositories are GitHub's needs none, and refusing to
	// start for a value no route of it reads would break a service this build
	// has nothing against.
	BaseURL string
	// BuildPairs is what a Bitbucket build's grant recorded and what the
	// proxy's own admission reads back for a build's call (B1, rule 9): the
	// repositories of the entry one build is baking, keyed on the project's
	// build identity and the build id (creds.PathBuildPair).
	//
	// It may be nil, and a nil one is a service that answers no Bitbucket build
	// at all: the grant refuses rather than naming a proxy whose every call
	// would be refused — a pairing that cannot be written is a grant that
	// serves nothing — and the proxy's build path refuses a call it cannot look
	// up. It is not required at construction, for BaseURL's reason: an
	// installation whose repositories are GitHub's needs no pairing and is a
	// service this build has nothing against, while a service that started
	// without one is the state of a deployment whose database client is not
	// wired for this node. *creds.RTDBStore is one.
	BuildPairs creds.BuildPairStore
	// Signs is the create-only write the one-signature mark is taken with
	// (C3.9e, D1074): the sign route's own node, which is why it is neither
	// DB's business nor State's. It may be nil, and a nil one is a service
	// that signs nothing — the route refuses rather than answering a
	// signature the mark would have bounded, and the refusal says so. It is
	// not required at construction because an installation that deploys no
	// review job signs nothing and is a service this build starts.
	// *rtdb.Client is one.
	Signs SignMarks
	// WorkflowSecrets reads the record `fugaro update` writes for a
	// repository's jobs (B3.1, B3.2): the workflow-secrets route serves a call
	// out of it and out of nothing else, so a service with no reader serves no
	// workflow secret at all (the route refuses rather than answering an empty
	// value) and *RTDBWorkflowSecrets is the implementation a deployment wires
	// (internal/cli/credentials_serve.go).
	//
	// It may be nil, and nil is the state of an installation whose database
	// client is not wired for this node: the route refuses, which is why this
	// is not required at construction the way Slips is — an installation that
	// predates this release has no record to read and is a service this build
	// still starts.
	WorkflowSecrets WorkflowSecretRecords
	// ProjectSecrets reads the project record that says which repositories may
	// fetch a project-shared workflow secret by name (IS3, D3328, D3333): a
	// version-2 workflow-secrets call and a build's read of a `fugaro_p_`
	// container are both admitted by it, and by it alone. It may be nil, and
	// nil is a service that serves no workflow secret by name — the routes
	// refuse rather than reading an absent record as "every repository is
	// allowed" (fail closed, G19). *RTDBProjectSecrets is the implementation a
	// deployment wires (internal/cli/credentials_serve.go).
	ProjectSecrets ProjectSecretRecords
	// RepoFiles reads a repository's own fugaro.yaml at its default branch
	// through the code host, which is where a workflow's `secrets:` are
	// declared (UO7, D3459): the workflow-secrets route and a repository
	// build's secret read both resolve the names they serve out of it, with the
	// credentials the bundle already holds. It may be nil, and nil is the state
	// of a deployment that reads no file: the routes then serve from the record
	// exactly as they did before this reader existed, which is why this is not
	// required at construction — a repository whose own root was never
	// re-applied with the switch on keeps its record and its mounts (G9).
	// *repoFiles, built by NewRepoFiles, is the implementation a deployment
	// wires (internal/cli/credentials_serve.go).
	RepoFiles RepoFileReader
	// RunsBucket is the installation's runs bucket — the bucket the storage
	// token route downscopes over (RS3, D3601) — as the module sets it on this
	// container (FUGARO_RUNS_BUCKET, credentials.tf).
	//
	// It may be empty, and empty is a deployment whose module does not name one:
	// the storage route then refuses with a service fault rather than minting a
	// boundary over no resource at all. It is not required at construction, for
	// the class-specific names' own reason (internal/cli/credentials_serve.go):
	// an installation whose module has not moved yet must still start.
	RunsBucket string
	// StorageRoot answers the token source the storage route mints its boundary
	// token FROM: the credentials account's own token, which stays in this
	// service. Nil is the deployment's own answer (Server.storageRoot):
	// google.DefaultTokenSource, the metadata server of the container the
	// service runs in. It is a seam and not a value — a hermetic test wires its
	// own, exactly as the bundle's source and the code host's reader are wired.
	//
	// It is a function because it is asked on EVERY call: a token source
	// captured once at startup would mint from a subject the metadata server
	// rotated away.
	StorageRoot func(context.Context) (oauth2.TokenSource, error)
	// AuditLog is where the service's audited acts are written (C1.13): every
	// line this service writes, the mint's (C2.1) and the probe's (C1.12)
	// included. There is one writer and one handler — Server.audit is the ONLY
	// auditor this service holds — so no act of it has a log of its own and an
	// operator reads one stream. The service builds its auditor from this
	// handler, armed with the bundle loader's own redaction (NewProbeAuditor),
	// so a credential's value cannot reach a line: the arming is not a caller's
	// to forget.
	//
	// It is a handler and not a logger, deliberately — see NewAuditor: a logger
	// carries whatever it was built with, and an attr or a group on an audit
	// line is a field the contract does not have.
	AuditLog slog.Handler
	// JobAccounts binds a job service account to the repository whose runs
	// are launched as it. It is the table the run-to-job binding is checked
	// against (N1), so an empty one leaves the deployment's own scope with
	// nothing to bind — which NewServer refuses unless the deployment handed in
	// a resolver of its own (Resolver), whose binding is its own.
	JobAccounts []JobAccount
	// RepoBuildAccounts are the installation's repositories' own build accounts
	// (B4.3, R5): the same rows AuthConfig.RepoBuildAccounts holds, and the
	// reason they are here as well is that they are the rows a converged
	// job-model installation keeps (J5c) — its three job classes are empty and
	// the builds are then the only rows that spell the GCP project this
	// installation's accounts live in. The profile-job class's admission is
	// held to that project (installationAccountDomain), so a deployment that
	// held none of them would leave the class underivable and refuse every ask
	// a profile job makes — the class a switched installation serves its runs
	// as.
	RepoBuildAccounts []RepoBuildAccount
	// ReviewAccounts are the installation's review jobs (C3.9a): the same rows
	// AuthConfig.ReviewJobAccounts holds, and the reason they are here as well
	// is that the pairing needs the account NAME — the name the published
	// admissions speak — where the verifier needs the class. A caller the
	// verifier answered as a review one whose email is not in this table is
	// refused (pairReview): the two lists are configured together, so a
	// disagreement is a deployment that cannot serve the class at all.
	//
	// It may be empty, and an empty one is the same statement an empty
	// SharedAccounts makes: this installation has no review job, so no caller
	// of that class exists.
	ReviewAccounts []ReviewJobAccount
	// SharedAccounts are the installation's shared project jobs (C3.9's coding
	// half): the same rows AuthConfig.SharedJobAccounts holds, and the reason
	// they are here as well is that the pairing needs the profile and the
	// repositories the row is bound to, where the verifier needs the class. A
	// caller the verifier answered as a shared one whose email is not in this
	// table is refused (pairShared): the two lists are configured together, so
	// a disagreement is a deployment that cannot serve the class at all.
	//
	// It may be empty, and an empty one is the statement an empty
	// SharedJobAccounts makes: this installation has no shared project job, so
	// no caller of that class exists.
	SharedAccounts []SharedJobAccount
	// Repos is the installation's repository table (RepositoryTableFor): the
	// slug a run identity carries to the canonical repository name the
	// published policy speaks. It is what pairs a review caller with a run,
	// because a review job's account names no repository (review.go), and it
	// is deliberately the same derivation the per-repository accounts are
	// bound by rather than a second spelling of it. A slug it does not hold is
	// refused, never guessed (D1066).
	Repos map[string]string
	// RepoAppIDs is the GitHub App ID the project records for each repository,
	// keyed by the same slug Repos is (the installation publishes it in
	// FUGARO_GITHUB_APP_IDS). It is what a read mint that names no App ID is
	// signed as (githubread.go's serviceAppID), so a person reads a
	// repository's Dockerfile without recording the App's number on their own
	// machine — the ID is not a secret, and a repository with no row here is
	// refused by name rather than minted under another App.
	//
	// It is read from the deployment and not from the caller, and it is
	// deliberately not a Terraform member per repository: it scales with
	// neither secrets nor credentials (CLAUDE.md's orthogonality rule).
	RepoAppIDs map[string]string
	// Client is the HTTP client the upstream call is made with. nil is a client
	// with the service's own bounds. Either way it is put through
	// upstreamClient, so the client that carries a credential never follows a
	// redirect: a caller cannot hand this service a client that would.
	Client *http.Client
	// Log is where the service's own lines go. nil is slog.Default().
	Log *slog.Logger
	// Now is the clock. nil is time.Now.
	Now func() time.Time
	// Resolver is the front door's scope resolver (C1, R1): the scope every
	// call of this deployment is served under. nil is the installation's own,
	// which NewServer builds over this configuration (scope_installation.go) —
	// one database, one bundle, one table, every route.
	//
	// A deployment that sets one still configures the readers above, because
	// NewServer validates them: they are what an installation's scope answers,
	// and a workspace's scope answers its own for the routes it serves
	// (scope_workspace.go, WS2). The field is how a workspace's deployment is
	// built without a second Server (WS5).
	//
	// Identity is the identity configuration the five identity routes are
	// served from (C1, R2; identity_config.go). Its zero value is an
	// installation not yet given an issuer, and the routes answer the
	// contract's "not served" on it (R7) — this release mounts them in every
	// service so that a launcher can ask and be told, rather than asking a
	// service that does not know the path. `credentials serve` reads it out of
	// the environment (LM22) and wires the issuer in (I1); no caller, no record
	// and no policy can set any of it.
	Identity IdentityConfig
	Resolver ScopeResolver
	// Mobile is the mobile service's mount (I1, F31): the three handlers C1's
	// two sides are, and the auditor the mobile acts are written through.
	//
	// A nil one is the DEFAULT mode — the private service this build has always
	// served — and mounts no mobile route at all: ServeHTTP's dispatch reads
	// this field once and never falls through between the two sets. A
	// deployment that starts `credentials serve --mobile` hands one in
	// (internal/cli's mobileServiceConfig), and NewServer then requires none of
	// the private service's configuration — the bundle, the job tables, the
	// cascade's state, the kill switches — because the public container holds
	// none of it and reads none of it.
	Mobile *MobileConfig
}

// Verifier is the part of C1.10's authenticator the service calls.
type Verifier interface {
	Verify(ctx context.Context, req Request) (Identity, error)
	// VerifyVerifier admits the caller of the verify route, which presents a
	// token and no Request at all (C3.9f): the path is answered ahead of
	// RequestFromHTTP, so the two identity headers a Request is built from are
	// not there to read.
	VerifyVerifier(ctx context.Context, tok string) (string, error)
	// VerifyReadCaller admits the caller of the Bitbucket read mint, which
	// presents a token and no Request for VerifyVerifier's reason and no new one
	// (BB4, B2): the path is answered ahead of RequestFromHTTP. It is the same
	// check against two more lists — the installation's people and its
	// coordinator (BB5) — and the classes are told apart by the list their
	// caller is in rather than by a flag on a route.
	VerifyReadCaller(ctx context.Context, tok string) (string, error)
	// VerifyPersonCaller admits the caller of the GitHub read mint
	// (githubread.go). It is VerifyReadCaller's mechanism against ONE list —
	// the installation's people — and that is the whole of the difference: the
	// GitHub read is the person's alone, because the coordinator job holds the
	// App credential itself and mints its own read-only token with it.
	VerifyPersonCaller(ctx context.Context, tok string) (string, error)
	// VerifyOrchestrator admits the caller of the merge mint (mergemint.go,
	// E16): the installation's orchestrator daemon, and nothing else. It is a
	// class of its own against one more list — the orchestrator accounts — and
	// its audience is this service's own URL alone: the daemon mints for the
	// service with --audiences, and the token a person's own credentials produce
	// (GcloudAudience) is refused here whatever list it was matched against.
	VerifyOrchestrator(ctx context.Context, tok string) (string, error)
	// VerifyLauncher admits the caller of the grant route (DS1.3, D1938), which
	// presents a token and no Request for the same reason as the three above:
	// the path is answered ahead of RequestFromHTTP. A launcher is a person on
	// the installation's roster, and what the grant needs of the token beyond
	// the address is the numeric `sub` — the owner a per-user credential's name
	// is checked against (R7) and the identity the slip records (DS1.1).
	VerifyLauncher(ctx context.Context, tok string) (LauncherCaller, error)
	// VerifyBuildCaller admits the caller of the build route (buildtoken.go,
	// B1): the installation's build identities, and nothing else. It is a class
	// of its own against one more list — the build service accounts — and its
	// audience is this service's own URL alone, like every class whose caller
	// is not a person. A build holds no run identity and is a job of no
	// repository, so the route it serves is answered ahead of RequestFromHTTP
	// and the class is all it has.
	VerifyBuildCaller(ctx context.Context, tok string) (string, error)
	// VerifyRepoBuild admits the caller of the build-credentials route
	// (build.go, B4.3): the installation's repositories' build accounts, and
	// nothing else. It is a class of its own against one more list — the
	// per-repository build service accounts — and its audience is this
	// service's own URL alone, like every class whose caller is not a person.
	//
	// It answers the ROW the address matched rather than the address, because
	// the route's whole binding is that row: the repository, the slug and the
	// provider a build is served are the row's and never a call's (G20). A
	// build holds no run identity and is a job of no repository, so the route
	// it serves is answered ahead of RequestFromHTTP and the class is all it
	// has.
	VerifyRepoBuild(ctx context.Context, tok string) (RepoBuildAccount, error)
}

// PolicyReader is the published policy as the service reads it: the project's
// shared node, and one repository's own node by slug.
type PolicyReader interface {
	Shared(ctx context.Context) (*projectpolicy.Policy, bool, error)
	Admissions(ctx context.Context, slug string) (*projectpolicy.RepoPolicy, bool, error)
}

// KillReader is the operator's stop switches as the service reads them.
//
// Stop reads the switches its caller honours, and the slug is what says which:
// a route that names a repository passes it and gets budget's pair (the global
// switch and that repository's own), and a route that names a person and no
// repository passes "" and gets the global switch alone. The empty slug means
// exactly that and is not a wildcard: a caller that has a repository always
// passes it, because the two reads are two, and the reader that builds a
// repository's path refuses an empty slug rather than answer "is this
// repository stopped" by leaving the repository's switch out of the read
// (budget.ReadKills).
type KillReader interface {
	Stop(ctx context.Context, slug string) (on bool, which string, err error)
}

// Patcher is the one database write the ended-run cleanup makes: several
// locations under one root in one atomic request, with nil deleting.
// *rtdb.Client is one.
type Patcher interface {
	Patch(ctx context.Context, root string, updates map[string]any) error
}

// RTDBPolicy is the published policy read from the database as the service's
// own account: the shared node, and one repository's node by slug. Decode is
// C1.2's reader, so a node this service reads is a node the publish path
// wrote.
type RTDBPolicy struct {
	// DB is the database; *rtdb.Client is one.
	DB Getter
}

func (p RTDBPolicy) Shared(ctx context.Context) (*projectpolicy.Policy, bool, error) {
	var raw json.RawMessage
	found, err := p.DB.Get(ctx, projectpolicy.PathShared(), &raw)
	if err != nil || !found {
		return nil, false, err
	}
	// The node is read the way a service on the far side of a Version bump must
	// read it: `fugaro update` deploys this service with the installation's
	// other pieces and migrates the policy in its last stage, so between the
	// two this binary meets a node its own strict Decode refuses — and every
	// cascade model call and every proxied Bitbucket request of a run in flight
	// would be refused with it, which is what the update may never do to a run
	// in flight (CLAUDE.md's HARD RULE). DecodeCarriedForwardShapeFree applies
	// the migration the CLI would have written to the bytes in memory, for this
	// reader alone, and writes nothing back: the node is the CLI's to migrate.
	//
	// It is the shape-free variant and not DecodeCarriedForward, and that is
	// this service's own limit: it has no way to make the operator's republish
	// and no way to write the node at all, so it may serve a carried node only
	// where the carry states what the operator's migration would state. A
	// version-3 node is refused for the reason that bump was a republish — its
	// derived Bitbucket block is in no node for the carry to find
	// (projectpolicy.ShapeFreeFloor, migrateV3ToV4's republish note) — while the
	// CLI's own reader of the node, which is the process that migrates it for
	// real, still carries one forward.
	return projectpolicy.DecodeCarriedForwardShapeFree(raw)
}

func (p RTDBPolicy) Admissions(ctx context.Context, slug string) (*projectpolicy.RepoPolicy, bool, error) {
	var raw json.RawMessage
	found, err := p.DB.Get(ctx, projectpolicy.PathRepo(slug), &raw)
	if err != nil || !found {
		return nil, false, err
	}
	rp, _, err := projectpolicy.DecodeRepo(raw)
	return rp, true, err
}

// RTDBKills is the operator's stop flag read from the database: budget.ReadKills
// for a route that names a repository (the pair a run honours and `fugaro budget
// kill` writes) and budget.ReadGlobalKill for one that names a person and no
// repository (KillReader.Stop's empty slug). Either way the service's stop flag
// is the switch an operator already has, and an unreadable switch is ON in both
// readers because the rule is one rule in one place (budget's fail-closed
// decode).
type RTDBKills struct {
	// DB is the database; *rtdb.Client is one.
	DB budget.KillGetter
}

func (k RTDBKills) Stop(ctx context.Context, slug string) (bool, string, error) {
	var (
		kills budget.Kills
		err   error
	)
	if slug == "" {
		// A person-facing route: the two git reads and the read mint name a
		// person and no repository, and the global switch alone stops them.
		kills, err = budget.ReadGlobalKill(ctx, k.DB)
	} else {
		kills, err = budget.ReadKills(ctx, k.DB, slug)
	}
	if err != nil {
		return false, "", err
	}
	on, which := kills.On()
	return on, which, nil
}

// Server is the credentials service: one http.Handler.
type Server struct {
	cfg  Config
	log  *slog.Logger
	now  func() time.Time
	jobs map[string]JobAccount
	// review is Config.ReviewAccounts by folded email: the same lookup the
	// verifier makes (NewAuthenticator folds the same way), held here because
	// the pairing and the cascade's offering rule both need the account name
	// rather than the class.
	review map[string]ReviewJobAccount
	// shared is Config.SharedAccounts by folded email, and it holds what the
	// pairing needs that the class alone does not say: the profile the account
	// belongs to and the repositories that profile is bound to (pairShared).
	shared map[string]SharedJobAccount
	audit  *Auditor
	// slips holds the slip bodies this service has verified, for the five
	// minutes R4 gives them (slipCache). It is this service's own memory and
	// not the store's: the store is what the record IS, and this is what one
	// process last read of it.
	slips *slipCache
	// markers holds each container's workflow-secret marker answer for a short
	// window (markerCache, F18, G2): the read is a Secret Manager LIST, its
	// low-quota call, and the per-secret resolution asks on every forwarded
	// model request. This service's own memory, like the slip cache.
	markers *markerCache
	// mergeMints is the merge mint's per-repository rate limit (E16, D2049). It
	// is this service's own memory, like the slip cache, and for a stronger
	// reason: what it bounds is a daemon looping on one endpoint, and a node
	// under creds/ would be a second writer of a fact nothing else reads.
	mergeMints *mergeMintRate
	// labels is the label route's own state (F22, D2439): the installation
	// tokens it has minted for itself and the two rate windows it counts its
	// acts in, one for the reads and one for the writes. It is this service's
	// own memory for the merge mint's reason, and the tokens are in it rather
	// than the store because a token this route mints never leaves the process
	// that mints it.
	labels *labelState
	// issues is the issue route's own state (D2718, B3): the installation
	// tokens IT has minted and the two rate windows it counts its acts in. It
	// is a value of its own and not a second use of labels, because the two
	// routes' tokens are minted at two different permission sets for the same
	// repository and App — one cache keyed by those two facts alone would serve
	// one route's act with the other's token (F39).
	issues *issueState
	// resolver is the front door's scope resolver (C1, R1): the one seam
	// between this service's two deployments, asked once per request by
	// ServeHTTP. It is built here and not read per call, because it is the
	// deployment's shape and not the call's.
	resolver ScopeResolver
	// pauses is what this service last answered each run about its pause, and
	// whether that run has since reported it had saved (pause.go). It is this
	// service's own memory, like the slip cache, and it is the one half of the
	// pause contract that is: what a RESUME reads is the record on disk
	// (creds/pauses), which outlives the process, while the question this
	// answers — did I just tell this run to pause, and has it already answered
	// me — is a question about a call, and a service that has restarted answers
	// it with a refusal, which is the direction that ends a run rather than
	// suspending a chain nothing resumes.
	pauses pauseBook
	// mobile is the mount of the public service (I1, F31): non-nil exactly when
	// this Server is the mobile one, in which case it serves the mobile route
	// set and no other. It is read once per call by ServeHTTP and is never
	// consulted by a private route.
	mobile *mobileMount
}

// NewServer validates cfg and returns the service.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Mobile != nil {
		// The public service (I1, F31): a SECOND mode of this one binary, whose
		// whole configuration is C1's mobile mount and none of the private
		// service's. The two are disjoint by construction and this branch is
		// what keeps them so: a mobile deployment configures no bundle, no job
		// table and no cascade, so validating them here would refuse the
		// container P5 deploys.
		return newMobileServer(cfg)
	}
	if cfg.Auth == nil {
		return nil, errors.New("credsvc: the service has no verifier")
	}
	if cfg.Bundles == nil {
		return nil, errors.New("credsvc: the service has no bundle loader")
	}
	if cfg.Policy == nil {
		return nil, errors.New("credsvc: the service has no policy reader")
	}
	if cfg.State == nil {
		return nil, errors.New("credsvc: the service has no credential state")
	}
	// The Bitbucket token store, built here from the state store the service was
	// already handed and never from a field of its own (I1): a token's status
	// lives in the creds state store's own subtree (T6, D2351), so a deployment
	// wires ONE store, and this value is the token half of it. It is built
	// before the wrap below, because the wrapper is a SELECTION's reader and
	// carries no token method — the store the token half needs is the one that
	// was configured.
	//
	// A state store that cannot keep a Bitbucket token's status leaves Selector
	// as it was, which is a service served by the bundle's legacy entry alone
	// (Config.Selector): the behaviour of an installation between T8's route and
	// this task, kept reachable so that no deployment is switched on by a build.
	//
	// The store is handed the hardened client and not cfg.Client as it stands,
	// because the hardening is done below: a deployment sets no Client at all,
	// and the project lookup would then run on http.DefaultClient, whose
	// timeouts and compression are not this service's. Hardening here rather
	// than moving the block is what keeps the type assertion on the store that
	// was configured — the stateReads wrap below is a selection's reader and
	// carries no token method — while giving the lookup the one client the
	// service sends upstream with.
	if cfg.Selector == nil {
		if statuses, ok := cfg.State.(creds.TokenStatusStore); ok {
			cfg.Selector = NewBitbucketTokenStore(statuses, upstreamClient(cfg.Client))
		}
	}
	// The state is read through this service's own reader (stateReads), which
	// labels the read that failed as it fails: a selection makes three reads of
	// the store — every credential's mark, every lease and the run's own
	// placement — and answers a failure with one type and one sentence, so
	// without the label the operator's line cannot say which node to look at
	// (refusallog.go). It is wrapped here rather than at each reader so that no
	// path can hold the store unlabelled, and it changes nothing else about it:
	// every method answers what it answered before.
	cfg.State = &stateReads{CascadeState: cfg.State}
	if cfg.Kills == nil {
		return nil, errors.New("credsvc: the service cannot read the stop switches")
	}
	if cfg.DB == nil {
		return nil, errors.New("credsvc: the service cannot remove an ended run's placement")
	}
	if cfg.Probes == nil {
		// A probe lease that cannot be written is a credential that can never
		// be probed, and a backed-off credential is cleared by nothing else: it
		// would be out of service for ever (C1.9's ProbeSucceeded is the only
		// transition off that mark). A service that cannot take the lease is
		// therefore not a service this build starts.
		return nil, errors.New("credsvc: the service cannot take the probe's one-at-a-time lease, so a backed-off credential could never come back")
	}
	if cfg.Slips == nil {
		// A service that cannot write a slip cannot grant a run anything: the
		// grant is the only way a run is ever handed the id its calls are bound
		// to (D1932), so a nil store is a service whose whole purpose is
		// unreachable rather than one whose slip route refuses — which is the
		// same statement NewServer makes about State and Probes, and the reason
		// a deployment has no flag to leave it out.
		return nil, errors.New("credsvc: the service cannot write a slip, so it can grant no run its credentials")
	}
	if cfg.AuditLog == nil {
		// The same refusal for the same reason one step further along: a probe
		// this service could not audit must not be made (D143), and one that
		// cannot be audited at all is one that cannot be made at all — which is
		// again a credential that never comes back. It is also the whole of the
		// service's audit: the auditor built from this handler is the one the
		// answer path and the mint write through, so a service without it is a
		// service whose every issuance and every mint would refuse.
		return nil, errors.New("credsvc: the service has no audit handler, so it cannot record a probe and a backed-off credential could never come back")
	}
	if len(cfg.JobAccounts) == 0 && len(cfg.Repos) == 0 && cfg.Resolver == nil {
		// The table is the INSTALLATION's binding (N1): it is what
		// installationResolver pairs a caller's verified account with, so an
		// empty one leaves the deployment's own scope with nothing to bind — and
		// a deployment that admits nobody is one an operator would read as
		// healthy while every run halted (D143). Either table answers it and
		// neither alone is the right question: they are the same rows read two
		// ways, and the job model's switch (J5c) takes the job out of them and
		// leaves the repository, so a switched installation has no per-repository
		// account to bind and still resolves every run's slug through the
		// repository table — while a deployment that holds neither is one that
		// binds nothing. A deployment that hands in a
		// resolver of its own binds its runs through that resolver instead: a
		// workspace's scope takes the calling account's member and repositories
		// from the published node (scope_workspace.go, C3), which is also the
		// only place they can come from, because the workspace's container
		// carries no job document and sets no FUGARO_JOB_ACCOUNTS
		// (internal/infra/tf's WorkspaceServiceEnv, WS6). THIS TABLE is not what
		// admits a caller there and its emptiness is not an admission: the
		// resolver's own front door is the workspace's verifier, and a caller it
		// does not admit is refused before any handler runs, while the handlers
		// that verify their caller themselves read cfg.Auth above, whose table is
		// the node's member accounts. Neither is this table, and a deployment
		// that handed none in admits nobody here.
		return nil, errors.New("credsvc: the service has no repository table, so it can bind no run to a repository")
	}
	if len(cfg.ReviewAccounts) > 0 && len(cfg.Repos) == 0 {
		// The review class's pairing is the account's admission to the
		// repository the run identity names, and the table is the only thing
		// that can name it: a service with review accounts and no table would
		// answer every review call with a refusal, which is fail-closed but is
		// not the service the deployment configured.
		return nil, errors.New("credsvc: the service has review job accounts and no repository table, so it can pair no review call with a run")
	}
	if len(cfg.SharedAccounts) > 0 && len(cfg.Repos) == 0 {
		// The same refusal for the shared class and the same reason: its
		// binding is the repository the run identity names, resolved through
		// the table, so a service with shared accounts and no table would
		// refuse every call of that class.
		return nil, errors.New("credsvc: the service has shared project job accounts and no repository table, so it can pair no shared call with a run")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	// The client is hardened whichever one it is: a client this service did not
	// build is still the client that carries the credential, so the rule that it
	// never follows a redirect is applied to it here rather than trusted to its
	// caller.
	cfg.Client = upstreamClient(cfg.Client)
	// The auditor is built here and not taken from the configuration: it must
	// be armed with this service's own bundle loader (NewProbeAuditor), which
	// is the one place the values it redacts live.
	audit, err := NewProbeAuditor(cfg.AuditLog, cfg.Bundles)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, log: cfg.Log, now: cfg.Now, jobs: make(map[string]JobAccount, len(cfg.JobAccounts)), review: make(map[string]ReviewJobAccount, len(cfg.ReviewAccounts)), shared: make(map[string]SharedJobAccount, len(cfg.SharedAccounts)), audit: audit, slips: newSlipCache(), markers: newMarkerCache(), mergeMints: newMergeMintRate(cfg.Now), labels: newLabelState(cfg.Now), issues: newIssueState(cfg.Now)}
	// The scope resolver (C1): the deployment's own, unless the configuration
	// named one. An installation's is built from this same Config — the one
	// database, the one table, the bundle — so that the front door and the
	// model path read a caller through the seam rather than through the
	// configuration, and a workspace's deployment hands in its own (WS5).
	s.resolver = cfg.Resolver
	if s.resolver == nil {
		s.resolver = installationResolver{s: s}
	}
	for _, ja := range cfg.JobAccounts {
		if ja.Email == "" || ja.Slug == "" || ja.Repo == "" {
			return nil, errors.New("credsvc: a job account with no email, slug or repository binds nothing")
		}
		if _, dup := s.jobs[ja.Email]; dup {
			return nil, errors.New("credsvc: the same job account is bound to two repositories")
		}
		s.jobs[ja.Email] = ja
	}
	for _, ra := range cfg.ReviewAccounts {
		if ra.Email == "" || ra.Account == "" {
			return nil, errors.New("credsvc: a review job account with no email or no value on the account axis binds nothing")
		}
		// Keyed by the folded email, exactly as the verifier keys its own
		// review table: the account Verify answers with is the CONFIGURED
		// spelling of the email it matched, so a deployment whose two lists
		// spell the same address in different cases would have the verifier
		// admit a caller this table could not look up — a miss on case alone,
		// and a pairing refused for a reason no operator could see.
		folded, ok := foldEmail(ra.Email)
		if !ok {
			return nil, errors.New("credsvc: a review job service account is not a printable ASCII email address")
		}
		if prev, dup := s.review[folded]; dup {
			if prev.Account != ra.Account {
				return nil, errors.New("credsvc: the same review job account is bound to two values of the account axis")
			}
			continue
		}
		s.review[folded] = ra
	}
	for _, sa := range cfg.SharedAccounts {
		if sa.Email == "" || sa.Profile == "" {
			return nil, errors.New("credsvc: a shared project job account with no email or no profile binds nothing")
		}
		// Keyed by the folded email, exactly as the verifier keys its own
		// shared table (NewAuthenticator) and for the reason the review loop
		// above gives.
		folded, ok := foldEmail(sa.Email)
		if !ok {
			return nil, errors.New("credsvc: a shared project job service account is not a printable ASCII email address")
		}
		if prev, dup := s.shared[folded]; dup {
			// One account, one profile: the verifier refuses the same
			// duplicate on its own list and by the same test
			// (NewAuthenticator), which is what keeps the class a caller is
			// admitted as and the binding it is paired by one answer.
			if prev.Profile != sa.Profile {
				return nil, errors.New("credsvc: the same shared project job account is bound to two profiles")
			}
			continue
		}
		s.shared[folded] = sa
	}
	// The launcher's pool (C2's lookup, PL4): the real one, in place of the
	// lookup a process that built no server holds. It is assigned here and not
	// in an init because the lookup reads THIS deployment — the project, the
	// published policy and the designation subtree are the Server's own — and a
	// process builds one server for the installation or the workspace it serves
	// (Config). The seam itself is C2's and is package-level (chain.go), so a
	// process that built two servers would have the later one's lookup answer
	// for both: no deployment does, and a test builds one per fixture.
	LauncherPools = launcherPools{s: s}
	// The run-scope source (C-RS, I-RS): the real one, in place of the stub C-RS
	// shipped — the claim set a verified run identity carries and the storage
	// token the boundary is cut down to. It is assigned here and not in an init
	// for the launcher pool's reason: every answer it gives is read off THIS
	// deployment's tables (the repository table above all), and a process builds
	// one server for the installation or the workspace it serves (Config).
	runScopeSource = serverRunScope{s: s}
	return s, nil
}

// ServeHTTP answers one call. Every path below either forwards the call or
// refuses it typed; there is no path that answers a call with a credential
// the policy did not admit.
//
// The order of the checks is the order of their cost and of their authority:
// the route, then the request as the contract reads it, then the two
// identities, then the binding between them, then the operator's stop flag,
// then the policy and the request itself, and only then the bundle and the
// cascade.
//
// The request's own check is deliberately before the bundle (the C1.11
// follow-up): the bundle is the one document that holds every credential, and a
// request the gateway would refuse — a model the project does not allow, a
// server tool, a shape the budget cannot bound — must be refused without a
// credential ever being read. The policy is read first because the check needs
// it: it is a policy read, not a credential, and a policy that cannot be read
// refuses the call either way.
//
// Two routes share that order, and the mint leaves it after the stop flag: the
// mint's whole admission is the two identities, the binding and the switch
// (C2.1, D145), and the policy, the cascade and the shape of a model call are
// none of its business.
//
// The verify route (C3.9f) does not share it at all, and it is the ONE route
// answered ahead of the shared parse. Every route above is admitted by
// RequestFromHTTP, which reads the two identity headers, and by Verify, which
// refuses a call that carries no run identity — and a verifier holds none: it is
// not a run of this installation and not a job of it. Left behind that parse, the
// route would refuse every verifier before the class was ever consulted, and the
// whole route would be dead configuration (spec §5.4). So the path is recognised
// first, the one token it carries is verified on its own by its own class, and
// its refusal is that class's own typed refusal — after which everything the
// verifier's handler needs is the call's own body and the key the account it
// names would be at.
//
// What this path answers is recorded (C1.13), one line per call: the issuance
// the cascade's answer is (cascade.go's answer), and every refusal from the
// binding on — the pairing of the two identities, the stop switches, the
// policy, the request's own reading, the bundle, the admissions and the
// cascade's own refusals. The refusals BEFORE that are not: a route this
// service does not serve, a request the contract cannot read and an identity it
// will not verify are answered before there is a run, a repository or a job this
// service could name, and the audit line's "who" is the identity Verify returned
// (Identity.Audit) and nothing a caller typed — which is also why the binding
// refusal, the first one that has a whole identity to name, is the first one
// recorded.
//
// The refusals with no line are the ones above that point, and only those: no
// refusal this service answers once it has an identity in hand goes
// unrecorded, the request-shape refusals included — they are answered before
// the bundle is read, which is why their line names no credential, but they are
// answered with the identity in hand and the status they carry is the
// contract's own word for them (wire.go's request_refused, audit.go's
// validErrorType). So there is no refusal on this path this log cannot say.
//
// A line carries the purpose and the credential of the ROUTE the call asked
// for and not the branch it was answered in, which is why the refusals above
// the mint's branch (the binding and the stop switches) read both off the URL:
// a stopped service mints nothing and proxies nothing, and which of the two was
// asked for is the one thing those refusals know — including that a mint's
// credential is the App key, the only one that endpoint has.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.mobile != nil {
		// The public service (I1, F31): its whole route set is C1's mobile one
		// and every other path is a 404. There is no fall-through, so a route
		// this mode does not mount is reached by no caller of either class.
		s.serveMobile(w, r)
		return
	}
	if !servedRoute(r) {
		// There is no other route, and in particular no admin route: D143's
		// "no admin endpoint" is kept by there being nothing to reach rather
		// than by a check inside a handler.
		s.refuse(w, http.StatusNotFound, "not_found",
			"this service serves POST "+MessagesPath+", "+CountTokensPath+", "+ProviderRoutePath+", "+ProviderCountTokensPath+", "+MintPath+", "+ContextTokenPath+", "+SignPath+", "+VerifyPath+", "+BitbucketReadPath+", "+GitHubReadPath+", "+MergeMintPath+", "+LabelPath+", "+IssuePath+", "+SlipPath+", "+SlipClaimPath+", "+runstore.PausePath+", "+PauseCancelPath+", "+PauseResumePath+", "+PauseRequestPath+", "+PoolDesignatePath+", "+PersonalPoolPath+", "+PersonalPoolGetPath+", "+WorkflowSecretsPath+", "+StorageTokenPath+", "+BuildTokenPath+", "+BuildCredentialsPath+", "+identitywire.TicketPath+", "+identitywire.ClaimPath+", "+identitywire.PairingPath+", "+identitywire.DevicePath+", "+identitywire.ProbePath+" and "+identitywire.JobPath+", and the run's own Bitbucket traffic under "+BitbucketProxyPrefix)
		return
	}
	// The scope this call is served under (R1, C1), asked once and before any
	// handler is dispatched: the resolver owns the reads that come before the
	// route — the two identities, the pairing — and answers the refusal itself
	// when one of them fails, so that no handler reads the deployment's
	// configuration for a caller. Everything below this line reads the scope,
	// and the scope travels to every handler through the request's context
	// (withScope), which is what keeps a handler's signature a handler's own.
	//
	// The resolver's three answers are told apart here, and the two failures are
	// NOT the same refusal (C1, ScopeFault): a refusal of the CALLER is the
	// verdict about the call the front door has always written, and a
	// *ScopeFault is the service's own failure — StatusUnavailable with
	// ErrorStateUnavailable, because a run's gateway reads a 403 as a missing
	// invoke grant and halts the run on it (R16), and a node that could not be
	// read is not a caller who is not admitted.
	sc, err := s.resolver.Resolve(ctx, r)
	if err != nil {
		s.refuseResolve(ctx, w, r, err)
		return
	}
	ctx = withScope(ctx, sc)
	if !sc.Serves(r.URL.Path) {
		// The route this scope does not serve (R14): a workspace serves the
		// model routes, a run's forge routes and its keep-warm route, and
		// refuses every other route — the review signing and verification, the
		// slips, the workflow secrets, the build tokens, the read mints, the
		// merge, the label and the issue routes — so that a member's run keeps
		// calling its own project's service for them (A2, D2988). It is asked
		// here rather than inside each handler, because a route that is refused
		// must reach no handler at all.
		s.refuseNotServed(ctx, w, r, sc)
		return
	}
	if r.URL.Path == VerifyPath {
		// The one route that is answered before the shared parse, and it has to
		// be: RequestFromHTTP reads the two identity headers below and Verify
		// refuses a call with no run identity, while the caller of this route
		// holds none and never will (C3.9f, spec §5.4).
		s.verify(ctx, w, r)
		return
	}
	if r.URL.Path == BitbucketReadPath {
		// The second route answered before the shared parse, for the verifier
		// class's reason and not a new one (BB4, B2): its caller is a person,
		// who holds no run identity either, so RequestFromHTTP would refuse the
		// call before its own class ever read the token. What replaces the parse
		// is this route's own read of the body (readReadRequest), and the
		// run-identity headers are refused by name inside the handler.
		s.bitbucketRead(ctx, w, r)
		return
	}
	if r.URL.Path == GitHubReadPath {
		// The third route answered before the shared parse, and for the same
		// reason as the other two (BB4, B2): its caller is a person, who holds
		// no run identity, so RequestFromHTTP would refuse the call before the
		// person class ever read the token. Its own read of the body is
		// readGitHubReadRequest, and the run-identity headers are refused by
		// name inside the handler.
		s.githubRead(ctx, w, r)
		return
	}
	if r.URL.Path == MergeMintPath {
		// The fifth route answered before the shared parse, and the orchestrator
		// daemon's reason is the other four's (E16, D2049): the daemon is not a
		// run of this installation and holds no run identity, so RequestFromHTTP
		// would refuse the call — for the missing identity headers — before the
		// daemon class ever read the token. Its own read of the body is
		// readMergeMintRequest, and the run-identity headers are refused by name
		// inside the handler.
		s.mergeMint(ctx, w, r)
		return
	}
	if r.URL.Path == LabelPath {
		// The sixth route answered before the shared parse, and the orchestrator
		// daemon's reason is the merge mint's (D2439): the daemon is not a run of
		// this installation and holds no run identity, so RequestFromHTTP would
		// refuse the call — for the missing identity headers — before the daemon
		// class ever read the token. What replaces the parse is this route's own
		// read of the call, and the run-identity headers are refused by name
		// inside the handler.
		s.labelRoute(ctx, w, r)
		return
	}
	if r.URL.Path == BuildTokenPath {
		// The seventh route answered before the shared parse, and the build
		// class's reason is the other six's (B1): a build reading a catalog
		// entry holds no run identity and is a job of no repository — it is the
		// project's build service account — so RequestFromHTTP would refuse the
		// call for the missing identity headers before the class ever read the
		// token. What replaces the parse is this route's own read of the body
		// (readBuildRequest below), and the run-identity headers are refused by
		// name inside the handler.
		s.buildToken(ctx, w, r)
		return
	}
	if r.URL.Path == BuildCredentialsPath {
		// The ninth route answered before the shared parse, and a repository's
		// build's reason is the other eight's (B4.3): a build holds no run
		// identity and is a job of no repository — it is the service account
		// its repository's image build and daily check run as — so
		// RequestFromHTTP would refuse the call for the missing identity
		// headers before the class ever read the token. What replaces the parse
		// is this route's own read of the body (readBuildCredentialsRequest),
		// and the run-identity headers are refused by name inside the handler.
		//
		// It is a route of its own rather than a branch of the build route
		// above, and the two are different classes: that one's caller is the
		// installation's catalog-build identity, which names no repository and
		// is answered the repositories its own entry's map puts on it, while
		// this one's is a repository's build, which is served that repository
		// and no other (G20).
		s.buildCredentials(ctx, w, r)
		return
	}
	if r.URL.Path == IssuePath {
		// The eighth route answered before the shared parse, and the orchestrator
		// daemon's reason is the merge mint's and the label route's (D2718): the
		// daemon is not a run of this installation and holds no run identity, so
		// RequestFromHTTP would refuse the call — for the missing identity headers
		// — before the daemon class ever read the token. What replaces the parse
		// is this route's own read of the call, and the run-identity headers are
		// refused by name inside the handler.
		s.issueRoute(ctx, w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, BitbucketProxyPrefix) && r.Header.Get(HeaderBuild) != "" {
		// The Bitbucket proxy's BUILD half (B1, rule 9): the data plane of the
		// identity the build route paired, and the one route of the build class
		// that is not the build route itself. It is answered ahead of the
		// shared parse for the build route's own reason — a build holds no run
		// identity, so RequestFromHTTP would refuse the call for the missing
		// identity headers before anything looked at its token — and the parse
		// is replaced by this route's own admission: the build's ID token
		// (VerifyBuildCaller, the same class list the build route reads), the
		// build id it names, and the pairing that id was recorded under.
		//
		// The gate is the header and not the token, and that is deliberate: a
		// RUN's proxy traffic never carries it (the run's forwarder adds the
		// two identity headers and nothing else, B1.6), so a run's call keeps
		// the admission below it — the parse, Verify and the pairing — with
		// nothing added to that path and no second verification of its token.
		// A caller that sets this header and holds no build identity is refused
		// here and never reaches the run's half.
		s.buildProxy(ctx, w, r)
		return
	}
	if r.URL.Path == SlipPath {
		// The fourth route answered before the shared parse, and the launcher
		// class's reason is the other three's: a launcher holds no run identity,
		// and the run it is asking for does not exist yet (D1937, D1938), so
		// RequestFromHTTP would refuse the call — for the missing identity
		// headers — before the class ever read the token. What replaces the
		// parse is this route's own read of the body (readGrantRequest), and the
		// run and the repository the call is for are its fields and not headers.
		//
		// The CLAIM route is deliberately not here: a claim is the run's own
		// first call and presents the two identities every other run call does,
		// so it goes through the shared parse below and is branched on after the
		// stop switches, exactly as the mint is.
		//
		// A WORKSPACE's service serves this route for ITSELF (R3, D2970): a
		// person's launch is the workspace's own grant, admitted by the
		// workspace's launcher class and held to the workspace's roster, and the
		// scope says which of the two the deployment is (personScopeOf). A
		// workspace whose own half is not wired has no person scope, and the
		// scope it resolved is the uncalled one — Serves is false and the call
		// never reaches here (servesWorkspaceRoute).
		if ps, person := personScopeOf(sc); person {
			s.personGrant(ctx, w, r, ps)
			return
		}
		s.slipGrant(ctx, w, r)
		return
	}
	if r.URL.Path == PoolDesignatePath {
		// The designation route, answered before the shared parse for the
		// launcher class's own reason one step further (PL4): its caller is a
		// person or a roster service account recording what its OWN runs are
		// served from, which is an act no run of this installation carries —
		// the runs it answers for do not exist yet — so RequestFromHTTP would
		// refuse the call for the identity headers it never had. The body is
		// this route's own read (readDesignateRequest).
		//
		// It is not a workspace's route: a workspace's service resolves it to
		// the unserved scope (aheadOfTheSharedParse, servesWorkspaceRoute), and
		// the member's own pool is the installation's answer, not the
		// workspace's.
		s.poolDesignate(ctx, w, r)
		return
	}
	if r.URL.Path == PersonalPoolPath {
		// The personal-pool route, answered ahead of the shared parse for the
		// designation route's reason exactly (PL9): its caller records or reads
		// the pool of its OWN runs, holds no run identity, and would be refused
		// by RequestFromHTTP for the identity headers it never had. The body is
		// this route's own read (readPersonalPoolRequest). Like a designation,
		// it is not a workspace's route: a personal pool lives in the project
		// (D3179 as amended), so a workspace's service resolves it to the
		// unserved scope.
		s.poolPersonal(ctx, w, r)
		return
	}
	if r.URL.Path == PersonalPoolGetPath {
		s.poolPersonalGet(ctx, w, r)
		return
	}
	if r.URL.Path == PauseRequestPath {
		// The pause-request route, answered ahead of the shared parse for the
		// cancel route's reason one step more (PR22): its caller is the run's
		// LAUNCHER asking it to suspend itself — a person or a roster service
		// account holding its own token, and no run identity at all, because the
		// run it asks about is one it launched rather than one that is calling.
		// The body is this route's own read (readPauseRequestCall), and what it
		// records is the launcher this service verified and the instant that
		// launcher asked its run back at: the figure the job may never choose
		// (R8, D3189), written where the run's own /pause reads it.
		s.pauseRequest(ctx, w, r)
		return
	}
	if r.URL.Path == PauseResumePath {
		// The manual resume route, answered ahead of the shared parse for the
		// cancel route's own reason (its mirror): its caller is the launcher of
		// the run whose pause it continues — a person or a roster service
		// account holding its own token, or the resident orchestrator's own
		// identity — and no run identity at all, because the run it starts is a
		// new one. The body is the grant reader's own ask, and the launcher it
		// verifies is held to the launcher the service recorded for that run's
		// pause.
		s.pauseResume(ctx, w, r)
		return
	}
	if r.URL.Path == PauseCancelPath {
		// The cancel route, answered ahead of the shared parse for the launcher
		// class's own reason one step further (PR10, D3197): its caller is the
		// launcher of the run whose pause it ends — a person or a roster service
		// account holding its own token, and no run identity at all, because the
		// run it cancels is one it launched rather than one that is calling. The
		// body is this route's own read (readPauseCancelRequest), and the
		// launcher it verifies is held to the launcher the service recorded for
		// that run's pause.
		s.pauseCancel(ctx, w, r)
		return
	}
	if _, isIdentity := identitywire.RouteFor(r.URL.Path); isIdentity {
		// The five identity routes (C1, R2), answered before the shared parse
		// for the slip's grant reason and not a new one: their caller holds no
		// run identity — a ticket is asked for before the run exists, and a
		// claim is the run's own first call — so RequestFromHTTP would refuse
		// the call for the missing identity headers before the class ever read
		// its token. What replaces the parse is each route's own read: the
		// caller's Google ID token off the Authorization bearer (the roster
		// class the slip's grant already uses) and its own body, read strictly
		// (identitywire.DecodeStrict).
		//
		// It is one door and not five because what is behind it is the issuer's
		// own handler, which reads the class and the body off the route itself;
		// until that is wired in (I1) every one of them answers the contract's
		// "not served" (R7), which is the answer the CLI of this release bridges
		// on.
		s.identityRoute(ctx, w, r)
		return
	}
	// The caller this call was resolved as (the resolver's own work: the two
	// identities verified, the pairing made). A route below this line is one the
	// shared parse answers, so a scope that named no caller here is a resolver
	// disagreeing with the front door, and it is refused rather than served an
	// empty identity: a service that paired nobody and served the call anyway
	// would be a service that admitted nobody in particular.
	id := sc.Caller()
	if !callerNamed(id) {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the call reached a route with no caller")
		return
	}
	// The request the call was parsed as, read here for the two raw tokens the
	// routes hand their readers as SCRUB values — the run's and the job's
	// identity, which must never reach a log — and for nothing else: every claim
	// a route acts on is a field of the identity the scope answered (C1.10),
	// which is what keeps this service from reading the caller's text twice.
	// The resolver made the same read before it verified the caller and refused
	// a malformed call itself, so a call that got this far cannot fail here; it
	// is read rather than assumed because a second reading of the same headers
	// has no other answer.
	req, err := RequestFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedRunIdentity, err.Error())
		return
	}
	// The purpose the call asks for and the credential a line for it names, and
	// what every refusal below is recorded as (C1.13): the route decides both
	// (routeAct, the one rule), and they are read here because every refusal
	// that follows — the binding, the stop switches and an unreadable switch —
	// is answered before the route is branched on, and because every refusal
	// below the mint's branch is recorded with THIS purpose as well: a line that
	// hard-coded one route's purpose would be a line an operator reads as
	// another call (a mint refused by the kill switch recorded as a proxied
	// model call was exactly that, before the purpose was read off the route).
	// A mint's line names the App key for the same reason
	// (routeAct): the credential the endpoint issues from is the endpoint's own
	// name for it, not a value read out of a bundle, which is why the mint
	// itself (auditMint, refuseMint) takes both from the same rule.
	purpose, credential := routeAct(r.URL.Path)
	// The canonical repository the pairing resolved: the identity's own signed
	// claim where it carries one, and the CALLER'S table (Repos, D1066) where it
	// does not — never guessed from the slug's own text. The resolver refused a
	// call it could not resolve, and the resolution is made here as well because
	// the table and the claim are what the policy, the admission, the proxy and
	// the mint are keyed by: a scope that answered a table without the slug it
	// has just admitted is a deployment disagreeing with itself, and it is
	// refused rather than served under an empty name. Where the table is a
	// workspace's own FENCE, a claim that disagrees with it is refused here
	// rather than allowed to widen it (R7).
	canonical, err := ResolveRepo(id.Repo, id.Slug, sc.Repos(), reposAreAFence(sc))
	if err != nil {
		s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnverified, ErrorUnverifiedRunIdentity,
			"the run identity is not a run of the calling job's repository")
		return
	}
	// The operator's stop switches this scope's callers are held to: the
	// installation's own pair for an installation, and the workspace's for a
	// workspace (R8's neighbour — a member's own stop switches are its own
	// service's business, and the workspace's are the workspace's).
	on, which, err := sc.Kills().Stop(ctx, id.Slug)
	if err != nil {
		// An unreadable switch is not an off switch (budget's own rule), so
		// the call is refused rather than served. The read is named on the
		// refusal's own line, because a switch that could not be read and a
		// switch that is ON are the same refusal type and the same status to a
		// run and two different incidents to the operator.
		s.refuseCallCause(ctx, w, id, purpose, credential, "", StatusUnavailable, ErrorStateUnavailable,
			"the operator's stop switches could not be read", labelRead(readKills, err))
		return
	}
	if on {
		// The operator's stop flag is the kill switch they already have
		// (the owner's answer of 2026-10-19): with either on, the service
		// issues no credential at all and answers a refusal the run halts on.
		// It is read before the bundle, so a stopped service reads no
		// credential at all.
		s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnavailable, ErrorStateUnavailable,
			"the credentials service is stopped by the "+which+" kill switch")
		return
	}
	if r.URL.Path != SlipClaimPath {
		// The slip the call presents, if it presents one (DS1.6, G3, G4, G12),
		// and only a scope that accepts one reads it (R18): a workspace's
		// callers present none — a member's call carries the job's identity and
		// the run's token and nothing else of the member's — so a call that
		// presents one is refused rather than served slip-less, which is what
		// "the workspace's upstream carries no member secret" means for the one
		// secret a call could carry.
		//
		// The slip is read after the stop switches — a stopped service reads no
		// slip either — and on every route but the claim's: a claim is not a
		// call that carries a slip, it is the call that TAKES one, and its own
		// read of the two headers is the once-only fence of D1941 (slipClaim).
		// A call that presents neither header is the slip-less path, which is
		// what this service served before the slips existed and what it goes on
		// serving (R9).
		if !sc.AcceptsSlip() {
			if presentsSlip(r) || presentsPersonSlip(r) {
				s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnverified, ErrorUnverifiedRunIdentity,
					"a call to this service carries no slip, and this one presented one")
				return
			}
		} else if binding, refused := s.verifySlipOfCall(ctx, r, id, sc); refused != nil {
			// The refusal names the read it was taken on when it was taken on
			// one (slipRefusal.cause): the slip's own record could not be read
			// is the one of these that is a failed read rather than an answer
			// about what the call said, and the two are one type and one status
			// to the run.
			s.refuseCallCause(ctx, w, id, purpose, credential, "", refused.status, refused.typ, refused.message, refused.cause)
			return
		} else if binding != nil {
			// The rest of the call is answered under the slip it was admitted
			// by: the audit line reads the two fields from here (Auditor.Write,
			// R5), the offering is fenced by it (slipOffering, G12) and the
			// claim secret is registered with the call's scrub (callScrubs), so
			// a value the run pasted into its own body reaches no upstream log.
			ctx = withCallSlip(ctx, binding)
		}
	}
	if r.URL.Path == runstore.PausePath {
		// The pause (R12, PR2's own call). It goes through the shared parse
		// below like the claim and not through the slip route's own admission:
		// the run presents the two identities every other run call does, and the
		// slip it carries is the one the model path verified (verifySlipOfCall).
		// Everything the service records about the pause is read from that slip
		// and from the answer it last gave the run (pauseRoute), so nothing on
		// this path is the job's word about who launched it.
		s.pauseRoute(ctx, w, r, id)
		return
	}
	if r.URL.Path == SlipClaimPath {
		// The claim (DS1.3, D1941). Everything above it is its admission and
		// nothing below it is: the run identity and the job's own token have
		// been verified, the pairing has fixed the repository the run belongs
		// to, and the operator's stop flag has been read, so a stopped service
		// claims nothing. It reads the slip the run names and decides from the
		// record alone — the run it binds, the account it expects and the claim
		// secret, if it was already claimed — and it consults no policy, no
		// bundle and no cascade: a slip is a grant, not a credential, and no
		// tier or admission has anything to say about it. Which of those names a
		// run is later served is DS1.6's call.
		//
		// A workspace's service serves this route too, for its own slips and out
		// of its own store (personClaim).
		if ps, person := personScopeOf(sc); person {
			s.personClaim(ctx, w, r, id, req, ps)
			return
		}
		s.slipClaim(ctx, w, r, id, req)
		return
	}
	if r.URL.Path == MintPath {
		// The mint (C2.1, D145). Everything above it is its admission and
		// nothing below it is: the run identity and the job's own token have
		// been verified, the binding between them has been made — which is what
		// fixes the repository the token is scoped to — and the operator's stop
		// flag has been read, so a stopped service mints nothing. The handler
		// reads that repository back out of the SCOPE rather than being handed
		// the row resolved here (WS17): the table is the scope's answer for this
		// caller, and a workspace's holds the calling job account's own
		// repositories and no other member's. It reads the bundle itself,
		// because the App key is in it, and it reads no policy of its own and
		// consults no cascade: an installation token is not a model credential
		// and no tier has anything to say about it. The one policy this route
		// is held to was read by the pairing above, and only for a shared
		// caller (pairShared): the project's answer for the calling job's
		// profile is what says that repository may be served, and the mint
		// reads no policy here because the gate belongs to the class's binding
		// rather than to the route.
		//
		// The review class reaches this endpoint too, and what it is served
		// here is the run's own claim set's decision (mintPermissions, D1065 as
		// F6 amends it): CSR1's read-only set for a claim set whose purpose is
		// `review`, never the run's write set over the repository the review is
		// about. The pairing above already refused a review identity of any
		// other shape, so a coding run launched into the review job never
		// reaches a mint at all.
		s.mint(ctx, w, r, id)
		return
	}
	if r.URL.Path == ContextTokenPath {
		// The context mint (C5b, D613). Everything above it is its admission and
		// nothing below it is, exactly as for the mint it sits beside: the two
		// identities have been verified, the pairing has fixed the repository
		// the calling run belongs to, and the operator's stop switches have been
		// read, so a stopped service reads no context repository either.
		//
		// It is a route of its own rather than a field of the mint's request for
		// one reason: the mint's body carries the App ID and NOTHING ELSE, which
		// is what makes "the repository is never the caller's to name" a property
		// of the endpoint rather than a check on a field (docs/git-providers.md),
		// and a repository list on that body would take that away. Here the
		// caller does name repositories, and that is admissible only because
		// naming one is not being served one: the run's claim set's context list
		// is the boundary, read before the policy and long before the key
		// (admitContextRepos), so an agent calling this service with the job's
		// identity gains nothing beyond its launch.
		//
		// It reads the bundle itself, because the App key is in it, and it reads
		// the allow-list that admits each context repository out of the calling
		// SCOPE's policy (WS17) — the installation's own store for an
		// installation, the member's project for a workspace — the same list the
		// launcher admitted them against, re-read here so `fugaro project repos
		// rm` narrows a run's reach from the next call on. It consults no cascade
		// and no budget: an installation token is not a model credential and no
		// tier has anything to say about it.
		s.contextTokens(ctx, w, r, id)
		return
	}
	if r.URL.Path == WorkflowSecretsPath {
		// The workflow-secrets route (B3.2, G19). Everything above it is its
		// admission and nothing below it is: the two identities have been
		// verified, the pairing has fixed the repository the calling job's
		// account is bound to, and the operator's stop switches have been read,
		// so a stopped service serves no workflow secret. It reads no policy
		// and consults no cascade and no budget: what it serves is not a model
		// credential and was chosen at no tier, and the one gate its own class
		// needs — that the caller IS a per-repository job of a workflow — is the
		// route's own (workflowsecrets.go), because it is a fact about the
		// ACCOUNT the pairing has just resolved. What it reads is the record
		// `fugaro update` wrote for the caller's repository and the one
		// container that record names, and nothing a caller sends can reach
		// either beyond the variable's name.
		s.workflowSecrets(ctx, w, r, id, s.jobRow(id, canonical))
		return
	}
	if r.URL.Path == StorageTokenPath {
		// The storage token route (RS3, D3601, F18). Everything above it is its
		// admission and nothing below it is: the two identities have been
		// verified, the pairing has fixed the repository this run belongs to —
		// which is the ONE fact the boundary is built from — and the operator's
		// stop switches have been read, so a stopped service mints no storage
		// token. It reads no policy, no bundle and no cascade and no record: a
		// storage token is not a model credential, the account's own token
		// comes from the metadata server rather than the bundle, and the
		// prefixes are derived from the slug of the identity the pairing
		// verified, which is the spelling the bucket's own keys are built from.
		s.storageToken(ctx, w, id)
		return
	}
	if r.URL.Path == SignPath {
		// The sign route (C3.9e). Everything above it is its admission and
		// nothing below it is: the two identities have been verified, the
		// pairing — for a review caller, the class's own, with the claim rule
		// of §3.3 — has fixed the repository the frame binds, and the
		// operator's stop flag has been read, so a stopped service signs
		// nothing. It reads the bundle itself, because the account's
		// review-signing key is in it, and it reads no policy and consults no
		// cascade: a signature is not a model credential and no tier or
		// admission has anything to say about it. The class is the route's own
		// gate and the handler makes it, because the key is the CALLER'S
		// account's.
		s.sign(ctx, w, r, id, req, purpose)
		return
	}
	if strings.HasPrefix(r.URL.Path, BitbucketProxyPrefix) {
		// The Bitbucket proxy route (B1.5). Everything above it is its
		// admission and nothing below it is: the two identities have been
		// verified, the pairing has fixed the repository this call is served
		// for (canonical, G3) — the run's own job account's repository for a
		// per-repository caller, and the run identity's own repository,
		// resolved through the installation's table and admitted by the
		// calling job's profile, for a review caller and for a shared project
		// job's caller (pairShared, G21) — and the operator's stop flag has
		// been read, so a stopped service proxies nothing. It reads the
		// project's published block itself — which is what admits the
		// repository, and whether the installation proxies it at all (G9) —
		// and the bundle, for the one token it forwards with; and it consults
		// no cascade, because a Bitbucket token is not a model credential and
		// no tier, admission or budget has anything to say about it.
		//
		// The shared class is served here (B5.3), and what binds its call is
		// the same three facts a per-repository caller's is, read over the
		// profile rather than over one row: the repository the request names
		// must be the identity's own, which the pairing answered with, and
		// that repository must be one the published block lists and one this
		// installation proxies (gitproxy.Decide, G3 and G9). The pairing is
		// what keeps the block's workspace-wide reach off every other
		// repository of the profile: a call the rules are handed is a call for
		// the identity's repository or for none at all.
		s.bitbucketProxy(ctx, w, r, id, canonical)
		return
	}
	if strings.HasPrefix(r.URL.Path, ProviderRoutePrefix) {
		// The provider route (C1, R11, KS4). Everything above it is its
		// admission and nothing below it is: the two identities have been
		// verified, the pairing has fixed the repository this call is a run of,
		// the operator's stop switches have been read, so a stopped service
		// serves no provider call, and the slip rule has been applied — a named
		// provider entry is a bundle key and not one of the grammar's names, so
		// no slip fences it (slipRequiresSlip). What it reads is the provider's
		// name off the call, the project's published policy and the bundle entry
		// the run's own VERIFIED repository and that name derive, and what rules
		// its call is judged by are the policy's — the block must name the
		// provider, the provider must claim the model, and the gateway's own
		// request check is applied over the policy's routes — rather than the
		// cascade's. The handler reads the scope itself (scopeOfCall), so the
		// caller is held to the state and the policy of the deployment that
		// answered it, exactly as the cascade's own handlers are.
		s.providerCall(ctx, w, r, id, purpose, req)
		return
	}
	// The project's policy, and the request itself, are read before the bundle:
	// the request's check needs the policy's allow-list, and neither is a
	// credential. A request the gateway's own rules refuse is answered here —
	// before the one document that holds every credential is read at all.
	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		// A node that is not there is not a read that failed, and labelRead
		// answers a nil err as nil: the two share one sentence and the line
		// still tells them apart, by the read it names and by the class.
		s.refuseCallCause(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable,
			"the project's policy could not be read", labelRead(readPolicyShared, err))
		return
	}
	cl, err := readCall(r, callScrubs(ctx, req))
	if err != nil {
		s.refuseCall(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	if r.URL.Path == MessagesPath {
		// Only the Messages path is held to these rules. The token count's body
		// is not a Messages body — it carries no max_tokens — and the gateway
		// does not hold it to them either (its own forwardFree), so a check
		// applied to it would refuse calls the gateway forwards.
		//
		// The project's own allow-list is read first, and a project that
		// publishes none is refused here: with no list this service has no
		// model rule to pin the call to, and the ceiling the run is held to
		// instead is the job's own configuration, which the service cannot read
		// (the owner's ruling of 2026-10-22 — fail closed, never "no rule").
		// The refusal is the same typed 400 as the check's own, and like it,
		// it is answered before the bundle is read: the sentence names the way
		// out and no credential value is anywhere in it, because none was
		// touched.
		if noAllowList := requestNoAllowListRefusal(shared); noAllowList != "" {
			s.refuseCall(ctx, w, id, purpose, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+noAllowList)
			return
		}
		// The pin is the project's allow-list and there are no routes: this
		// path forwards to the Anthropic upstream, where an accepted call goes
		// whatever its model is called, so the two rules that are about a
		// provider route have no call to be about here (requestRefusal). The
		// provider route's own path passes both, with the policy's providers as
		// its routes (providerCall).
		refusal, err := s.requestRefusal(shared, cl.body, requestPin(shared), nil)
		if err != nil {
			// The project's own prices could not be read: a state the caller
			// cannot fix, and never a refusal of what it sent. The read is
			// named on the refusal's own line like every other one of this
			// path's: the sentence says which block it was, and the label and
			// the class say that it was the build of the table and not the
			// policy node that failed.
			s.refuseCallCause(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable,
				"the project's model prices could not be read", labelRead(readPolicyPrices, err))
			return
		}
		if refusal != "" {
			// The gateway's own sentence, and the one thing this service's
			// answer adds to it: the refusal happened before any credential was
			// read. The sentence does quote the request's own model ID and the
			// tool type or field it objects to — that is what makes it
			// actionable — but no credential value is anywhere in it: none was
			// touched.
			s.refuseCall(ctx, w, id, purpose, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+refusal)
			return
		}
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		// Fail closed, and name the CLASS of what is wrong without ever
		// carrying a value, a key or another package's text (BundleRefusal):
		// the loader's own error carries the key it is about for the operator,
		// and the run reading this refusal is not the operator. What the run
		// cannot be told and the operator can is on the service's own line: the
		// loader's error reaches it as its Go type and never as its text.
		s.refuseCallCause(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable,
			BundleRefusal(err), labelRead(readBundle, err))
		return
	}
	// CS1: a project that publishes a routing table has its model calls served
	// by the chain its entry names (R4), and such a call never reaches the
	// cascade's own offering below: the chain REPLACES the fixed tier order, so
	// the crafts, the admission intersection and the fixed order are the path of
	// a project that publishes no table. A project that publishes none answers
	// here unchanged (PublishedTable's own default), which is every installation
	// not yet migrated and every existing test.
	binding, _ := callSlipOf(ctx)
	chainSel := &creds.Selector{Store: sc.State(), Settings: settingsOf(shared), Now: s.now}
	plan, byChain, cerr := s.chainFor(ctx, cl, id, canonical, shared, b, binding)
	if cerr != nil {
		var cr *chainRefusal
		if errors.As(cerr, &cr) {
			// A refusal the walk itself wrote: it names its own status and type,
			// and it is audited by the one path that audits refusals — one line,
			// and no value in it, because no credential was touched.
			s.refuseCall(ctx, w, id, purpose, "", "", cr.status, cr.typ, cr.what)
			return
		}
		s.refuseCallCause(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable,
			"the call's routing table could not be read", labelRead(readPolicyShared, cerr))
		return
	}
	if byChain {
		chainSel.Model = plan.model
		cl.chain = &chainWalk{
			plan:  plan,
			sel:   chainSel,
			cl:    cl,
			asked: cl.body,
			run:   creds.Run{Slug: id.Slug, ID: id.Run},
			// C2's picker is PL3's own rule over the scope's state: a pool's
			// members are judged and picked by the same free/Settings algebra the
			// selection uses, so a pool is one more place a credential comes from
			// and not a second vocabulary.
			pick: creds.PoolRule{Store: sc.State(), Settings: settingsOf(shared), Now: s.now},
			now:  s.now,
		}
		// tried is the chain's own record of what it dropped, and cands is the
		// flattened members — every member a probe may be owed on, because the
		// plan decided which sources this call may go out on and the policy's
		// tier gate is not asked a second time (probeCandidatesFor): the chain
		// REPLACES the fixed tier order, so applying it here would leave a
		// source the walk serves with a mark no probe could ever clear. forward
		// keeps its whole loop — the money, the 401 and the 429, the switch, U7
		// — and the chain changes only the ORDER it walks.
		s.forward(ctx, w, cl, chainSel, id, b, chainMembers(plan), plan.skipped)
		return
	}
	cands, strategy, exclusive, notAdmitted, err := s.candidatesFor(ctx, id, canonical, shared, b, cl.body)
	if err != nil {
		// Two refusals share this branch and they are not the same answer. A
		// state the caller cannot fix — the admissions or the crafts could not
		// be read — is this service's own sentence. A narrowing the crafts
		// leave empty is the operator's configuration, and it carries its own
		// sentence, built from the published node: the pool, the access and the
		// switch or the path that would let it serve.
		var refusal *poolRefusal
		if errors.As(err, &refusal) {
			// The class the walk set is the answer, and the two are not the
			// same refusal: a walk that narrowed a candidate LIST to nothing
			// read the state and found this call no candidate, which is
			// no_candidate_credentials and carries the list; every other walk's
			// refusal is about the call or about a document, and it keeps the
			// service's own sentence under state_unavailable.
			if refusal.class == ErrorNoCandidateCredentials {
				s.refuseCandidates(ctx, w, id, purpose, refusal.message, refusal.tried)
				return
			}
			s.refuseCall(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable, refusal.message)
			return
		}
		s.refuseCall(ctx, w, id, purpose, "", "", StatusUnavailable, ErrorStateUnavailable, "the repository's admissions could not be read")
		return
	}
	// The slip's own fence on the offering (G12, R9), and the last thing
	// between the candidates and the cascade: a credential that belongs to a
	// person or to the project is served only under a slip that names it.
	//
	// binding was read above, before the chain was asked whether it serves this
	// call at all, and it is the same value: callSlipOf is a pure read of the
	// call's own context.
	cands, notAdmitted = slipOffering(binding, cands, notAdmitted)
	// R7's candidate is already in this list, first, and already marked as the
	// call's own exclusive one: it is assembled where the list is built
	// (candidates, cascade.go) and never here, so the entry that is SERVED and
	// not only the entry that is offered is the person's own token (D2974,
	// D3144), and the class the reader answers is the sentence the call is
	// refused with.
	// The strategy travels with the candidate list it was answered for
	// (candidates, roundrobin.go; MC7): a pool asking for round-robin is served
	// by the rotation, and every other list by the cascade's own rule. It is
	// read once, here, for the whole call — the selector is rebuilt per call and
	// never per attempt — so WHICH rule decides a call is settled before the
	// first credential is chosen and no retry can turn a failover call into a
	// rotating one or the other way round.
	//
	// That is a statement about the strategy, not about the counter: forward
	// selects once per attempt, so a retry after a 429 selects again over the
	// pool the failed attempt was taken out of (retryPool), the placement the
	// first selection wrote names a member that pool no longer holds, and the
	// rotation takes a second turn — which is what it should do, because that
	// retry is a fresh choice among the members that remain and two of them
	// sharing one turn would land on one member. A call that meets a 429 on its
	// first member therefore reads the counter at 2 for the one client call.
	// D154 and D874 are untouched by that: a run stays on the credential its
	// placement names, and the retry leaves it only when the attempt that just
	// failed was that same credential — the one case where staying would spend
	// the retry on the mark that was just written.
	// The selector is built over the SCOPE's state and not the deployment's
	// (R1, R8): every mark this call writes — the placement, the cooldown, the
	// repository's recorded auth — lands in the database of the scope that
	// answered the caller, which for a workspace's member is the workspace's
	// own and never the member's machine or the installation's.
	// Exclusive is R7's candidate when this call has one — the person's own
	// token their slip entitles them to — and it is the SELECTION that is told
	// so rather than the list that is marked: serving a candidate outright is a
	// fact about this call and not about the credential, so the name the
	// offering read once travels here (candidates, creds.Selector.Exclusive).
	sel := &creds.Selector{
		Store: sc.State(), Settings: settingsOf(shared), Now: s.now,
		Strategy: strategy, Exclusive: exclusive,
	}
	s.forward(ctx, w, cl, sel, id, b, cands, notAdmitted)
}

// requestRefused is what every request refusal begins with: the gateway's own
// sentence follows it. A caller reading it learns the two things that are not
// in the gateway's sentence — that this is the request being refused and that
// the refusal came before any credential was read — and no credential value is
// in either.
const requestRefused = "the request is refused before any credential is read: "

// refuse writes one typed refusal. It is the only way this service answers a
// call it does not forward, so every refusal carries a type the runner
// switches on and a sentence that names no credential value.
func (s *Server) refuse(w http.ResponseWriter, status int, typ, message string) {
	WriteWireError(w, status, WireError{Error: typ, Message: message})
}

// refuseNotServed is the front door's refusal of a route the scope does not
// serve (R14): a workspace serves the model routes, a run's forge routes and
// its keep-warm route, and refuses every other route, which is what tells a
// member's run to keep calling its own project's service for them.
//
// It is answered before any handler is dispatched, and it is the one refusal of
// this service that can be written with or without a caller: a route answered
// before the shared parse has no verified identity, so its refusal is the
// service's own and writes no audit line (refuse, the 404's own spelling), and
// a route of the shared parse — the sign route is one a workspace refuses — has
// one, so its refusal is written through refuseCall like every other refusal of
// a verified caller and the operator's line names the route, the caller and the
// purpose it asked for.
//
// The type is unverified_job_identity rather than one of its own, and that is
// the wire's rule and not a shortcut: a run's gateway halts on a refusal type it
// does not know (internal/gateway's serviceAnswer), so a type this release
// invented would halt a member's run with "the service answered something this
// gateway cannot read" where the fact is that the run called a service that
// does not serve its route. The sentence says which refusal this is, and the
// caller of a route a workspace refuses is a caller that workspace does not
// admit to that route — which is what the type says.
func (s *Server) refuseNotServed(ctx context.Context, w http.ResponseWriter, r *http.Request, sc Scope) {
	const message = "this service does not serve this route: a run calls its own project's service for the routes its workspace does not serve"
	call := sc.Caller()
	if !callerNamed(call) {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, message)
		return
	}
	purpose, credential := routeAct(r.URL.Path)
	s.refuseCall(ctx, w, call, purpose, credential, "", StatusUnverified, ErrorUnverifiedJobIdentity, message)
}

// refuseResolve answers what the resolver's Resolve returned, and it is the one
// place the three answers C1 fixes are read apart.
//
// A *ScopeFault is the SCOPE's own failure and never a verdict about the caller:
// it is answered as this service's own — StatusUnavailable with
// ErrorStateUnavailable — because a 403 halts a run's gateway as a missing
// invoke grant (R16) and a node that could not be re-read is not a caller who is
// not admitted (D143: a refusal the run halts on, never a fallback). The audit
// rule is not suspended for it: a fault carries the Caller the resolver had
// verified when it failed, and that identity gets the one line every refusal
// after a verification writes — while a fault that carries none is answered
// before there is an identity to record, exactly as today's pre-identity
// refusals are (audit.go, SECURITY.md).
//
// Everything else a resolver answers is a refusal of the CALLER, and the
// resolver built it where the read that refused the call happened: it is
// answered here by the very function it carries, which is the code this gate
// ran before the reads moved into the resolver. An error that is neither is a
// resolver disagreeing with C1, and it is answered as the service's own failure
// with its sentence — never as a refusal of a caller whose verification nothing
// described.
func (s *Server) refuseResolve(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	var fault *ScopeFault
	if errors.As(err, &fault) {
		const message = "the scope this call is served under could not be built"
		if fault.Caller == nil {
			s.refuse(w, StatusUnavailable, ErrorStateUnavailable, message)
			return
		}
		purpose, credential := routeAct(r.URL.Path)
		s.refuseCallCause(ctx, w, *fault.Caller, purpose, credential, "", StatusUnavailable, ErrorStateUnavailable, message, fault)
		return
	}
	var refusal *callerRefusal
	if errors.As(err, &refusal) {
		refusal.answer(ctx, w, r)
		return
	}
	s.refuse(w, StatusUnavailable, ErrorStateUnavailable, err.Error())
}

// callerNamed reports whether a scope named a caller at all. C1's Caller
// answers the run identity the call's token proved for every route the shared
// parse answers, and the zero Identity for a route answered ahead of it (a
// person, a daemon, a launcher or a build holds no run identity), so what tells
// a scope that admitted a caller from one that named none is that every
// verified class fills a repository slug or a build id and no class fills
// neither: `Run` is the fr claim and `Slug` the fs one, and a build's proxy
// identity carries the build id instead of both.
func callerNamed(id Identity) bool {
	return id.Slug != "" || id.Run != "" || id.BuildID != ""
}

// jobRow is the per-repository job's own row as the deployment published it:
// the account, the repository the call's pairing resolved and the workflow whose
// job it is (a repository has one job account per workflow, and the account and
// not the caller's header is what says which one a call is served by).
//
// It is read where a route serves a job account — the mint and the workflow
// secrets, neither of which a workspace's deployment serves (R14) — and never on
// the model path, which is what keeps the cascade's readers the scope's. The
// pairing has already held the call to this account, so the two assignments fill
// a review or a shared caller's row, whose account names no repository of its
// own and whose repository is the pairing's answer.
func (s *Server) jobRow(id Identity, canonical string) JobAccount {
	ja := s.jobs[id.JobAccount]
	ja.Email, ja.Slug, ja.Repo = id.JobAccount, id.Slug, canonical
	return ja
}

// presentsSlip answers whether the call carries either of the slip's two
// headers. It reads the headers and nothing else: what it is asked is whether
// this is a call the scope must not serve at all (R18), and that is answered
// before the slip's own content is read — a scope that accepts no slip refuses
// the call rather than parsing what it presented.
func presentsSlip(r *http.Request) bool {
	return r.Header.Get(HeaderSlip) != "" || r.Header.Get(HeaderSlipClaim) != ""
}

// presentsPersonSlip answers the same question for the WORKSPACE's two headers
// (creds.PersonSlipHeader, creds.PersonSlipClaimHeader). It is a separate
// function and not a fourth arm of presentsSlip because the two are read in
// different places: a call to the workspace's service is refused when it
// presents a MEMBER's slip, and a call to an installation's when it presents a
// workspace's (F13 — each slip is presented to the service that granted it).
func presentsPersonSlip(r *http.Request) bool {
	return r.Header.Get(creds.PersonSlipHeader) != "" || r.Header.Get(creds.PersonSlipClaimHeader) != ""
}

// verifySlipOfCall reads and verifies the slip a call presents, whichever of
// the two classes the scope serves (DS1.6, R3, R4, F13).
//
// **The two slips are told apart by their headers and by nothing else**, which
// is what keeps one route serving one deployment: a scope that serves people
// reads the workspace's two headers, a scope that does not reads the member's
// two, and a call that presents the OTHER class's is refused rather than served
// slip-less — a run that presented the wrong slip is a run whose calls would
// otherwise be served by the shared entries while the slip it holds names a
// credential it means to use, which is the silent fall D2974 refuses.
func (s *Server) verifySlipOfCall(ctx context.Context, r *http.Request, id Identity, sc Scope) (*slipBinding, *slipRefusal) {
	ps, person := personScopeOf(sc)
	switch {
	case person && presentsPersonSlip(r):
		return s.verifyPersonCallSlip(ctx, r, id, ps)
	case person && presentsSlip(r):
		return nil, &slipRefusal{StatusUnverified, ErrorUnverifiedRunIdentity,
			"a call to this service carries the workspace's own slip and no member's, and this one presented a member's", nil}
	case person:
		return nil, nil
	case presentsPersonSlip(r):
		return nil, &slipRefusal{StatusUnverified, ErrorUnverifiedRunIdentity,
			"a call to this service carries this installation's slip and no workspace's, and this one presented a workspace's", nil}
	}
	return s.verifyCallSlip(ctx, r, id)
}

// refuseIdentity answers a Verify refusal, and does the one piece of work a
// refusal can require.
//
// When the refusal is that the run has ended, the run's placement under
// creds/ is removed (re-review of C1.9, finding N4). C1.9 never deletes a
// run's creds/current node and deletes a lease only once it has lapsed and the
// residue above its own bound has been passed, so without this the nodes of
// every run the project has ever had accumulate — and this call path, whose
// liveness check is what learns a run has ended, is where the deletion
// belongs.
//
// The removal is one atomic Patch of both nodes, because the pair is one fact
// about the run (creds' SetPlacement writes them the same way), and it is
// best-effort in exactly one sense: the refusal is answered whatever it does,
// since a caller whose run has ended must be refused whether or not the
// cleanup landed, and the next call for that run will try again.
//
// A run that has ended is also where its slip ends (endEndedRunsSlip): the two
// are the same fact seen twice, and this refusal is the only place the service
// learns it.
func (s *Server) refuseIdentity(ctx context.Context, w http.ResponseWriter, r *http.Request, err error) {
	var ended *RunEnded
	switch {
	case errors.As(err, &ended):
		s.forgetRun(ctx, ended.Slug, ended.Run)
		s.endEndedRunsSlip(ctx, r, ended)
		s.refuse(w, StatusUnverified, ErrorUnverifiedRunIdentity, err.Error())
	case errors.Is(err, ErrUnverifiedJob):
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
	case errors.Is(err, ErrUnverified):
		s.refuse(w, StatusUnverified, ErrorUnverifiedRunIdentity, err.Error())
	default:
		// The state the identity must be checked against could not be read:
		// a refusal the run halts on, never a fallback (D143).
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, err.Error())
	}
}

// forgetRun removes a run's placement from the cascade's state: the credential
// it was on, and the lease it held.
//
// It is written here rather than in internal/creds because it is not a
// selection's business — creds.CascadeState deliberately has no delete, so that no
// selection can drop another call's mark — and because the paths it names are
// creds' own exported builders, so the deletion cannot drift from the writes.
// The failure is logged and not raised: a caller whose run has ended is
// refused either way.
func (s *Server) forgetRun(ctx context.Context, slug, run string) {
	r := creds.Run{Slug: slug, ID: run}
	if err := s.cfg.DB.Patch(ctx, "", map[string]any{
		creds.PathCurrent(r): nil,
		creds.PathLease(r):   nil,
	}); err != nil {
		s.log.Warn("credsvc: an ended run's placement could not be removed", "error", err)
	}
	s.pauses.forget(slug, run)
}

// slipBodyTTL is how long the body of a slip this service verified is held in
// memory (R4, F14): five minutes, which is the plan's number and not a tuning
// knob.
//
// What the window buys is a model call decided without a read of the database:
// a slip is read on EVERY call a run makes, and its body is written twice in a
// run's life — the grant and the claim — so a read per call is a read the
// record does not need. What the window costs is that a change to the slip's
// OWN fields (an ended record, an edited Allowed set) is seen up to five
// minutes late, and that is the trade R4 and F14 accept.
//
// What it must never answer is the run's own liveness and the operator's stop
// switches, and neither is here: the outcome is read per call by auth.go's
// checkLive as it always was, the switches by ServeHTTP, and the runtime is a
// field of the body the decision is recomputed from on every call — so an
// expiry that arrives inside the window still ends the record at that call.
const slipBodyTTL = 5 * time.Minute

// slipCache holds the slip bodies this service has verified, one entry per slip
// id, each good for slipBodyTTL from the read that put it there.
//
// What it holds is a BODY and never a DECISION: every call re-asks the record's
// own questions of the body it finds — is this the call's run and account, is
// this the claim secret, is the runtime still running — so the cache can never
// serve a call the record would refuse, and what it hides is a change to the
// fields and nothing else.
//
// Only a record this service read back and admitted a call by is ever written
// into it (verifyCallSlip). That is what keeps the map the installation's own
// slips: the key is an id a CALLER chose, so a cache that remembered whatever
// an id turned up would be a place for one caller to plant a record another
// call is decided from.
type slipCache struct {
	mu      sync.Mutex
	entries map[string]slipEntry
}

// slipEntry is one cached body and the instant it was read.
type slipEntry struct {
	sl creds.Slip
	at time.Time
}

func newSlipCache() *slipCache { return &slipCache{entries: map[string]slipEntry{}} }

// get answers the body held for id, if one is held and its window has not
// passed at now. An entry past its window is dropped where it is found rather
// than by a sweeper, because a sweep is the eviction the spec says this cache
// has none of: a slip whose calls stop leaves its entry behind until the
// instance goes away, and a cache that is per instance and lost on scale-to-zero
// is what the spec accepts in exchange for reading the record once in five
// minutes.
func (c *slipCache) get(id string, now time.Time) (creds.Slip, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok {
		return creds.Slip{}, false
	}
	if !now.Before(e.at.Add(slipBodyTTL)) {
		delete(c.entries, id)
		return creds.Slip{}, false
	}
	return e.sl, true
}

// put holds one verified body for its window.
func (c *slipCache) put(id string, sl creds.Slip, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[id] = slipEntry{sl: sl, at: now}
}

// forget drops any body held for id. It is called where the service ENDS a
// record itself — the max runtime, the run's outcome — because a record that is
// gone needs no window, and one that is ended and then re-granted under the
// same id (which only a collision could do) must not be read from a body read
// before it.
func (c *slipCache) forget(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

// slipBinding is the slip a call was ADMITTED under: the id, the owner the
// grant recorded and the names it allows, all taken from a record verified as
// this call's, this account's, claimed with the secret it presented and still
// inside its runtime (verifyCallSlip).
//
// verifyCallSlip is the only thing that builds one, and that is the point: the
// fence below (slipOffering) and the audit line's two fields (Auditor.Write)
// read a binding as "this call was checked", and a value that could be built
// anywhere would be a claim the service had not verified.
type slipBinding struct {
	id      string
	owner   string
	allowed []string
	// slip is the WHOLE record the binding was verified from, and BOTH readers
	// carry it: verifyCallSlip for an installation's call and
	// verifyPersonCallSlip for a workspace's. The chain walk reads the run's
	// launcher and its grant off it (chain.go's planSource, grantOf,
	// principalOf), so a binding that left it out would resolve no launcher's
	// pool for exactly the runs the pool is for — a project run's call is the
	// installation reader's.
	//
	// It travels with EVERY record either reader verifies, the one whose grant
	// covers nothing among them: the empty grant is the release-behind launcher,
	// and the walk answers it from the old record rather than from the table
	// (chain.go's chainFor), so a binding that left the record out would move
	// that run.
	//
	// A binding with no record is therefore not "this call was not admitted
	// under a slip". It is the fail-closed direction of the gate — planSource
	// resolves no pool for one, and grantOf answers "a run nothing granted" —
	// which no reader produces today.
	slip *creds.Slip
	// secret is the claim secret the call presented. It is held for ONE thing:
	// registering it with the call's scrub (callScrubs), so a value the run
	// pasted into its own body reaches no upstream log. Nothing writes it
	// anywhere else.
	secret string
}

// names reports whether the slip allows a credential name. A nil binding — a
// call with no slip — allows none, which is the fail-closed half of G12 read at
// its narrowest: the receiver is nil-safe so the caller does not have to be.
func (b *slipBinding) names(name string) bool {
	return b != nil && slices.Contains(b.allowed, name)
}

// ctxCallSlip is the key a verified slip travels under for the rest of its
// call.
//
// The line it is for is written by the code that ANSWERS the call — cascade.go's
// auditCall, refuseCall and answer — and that code is not the code that
// verified the slip. The request's context is the one thing every one of those
// writers already holds, and it is the call's own: a value put here is read by
// the lines of this call and by no other, which is what R5's two fields are.
// The alternative — a parameter threaded through the cascade — is the interface
// of a task that is not this one.
type ctxCallSlip struct{}

// withCallSlip hangs a verified slip on the call's context.
func withCallSlip(ctx context.Context, b *slipBinding) context.Context {
	return context.WithValue(ctx, ctxCallSlip{}, b)
}

// callSlipOf answers the verified slip of the call ctx belongs to, if it was
// admitted under one.
func callSlipOf(ctx context.Context) (*slipBinding, bool) {
	b, ok := ctx.Value(ctxCallSlip{}).(*slipBinding)
	return b, ok && b != nil
}

// callScrubs is what readCall must keep out of the forwarded request: the
// caller's own two tokens, and — when the call was admitted under a slip — the
// claim secret it presented.
//
// The secret is a credential the run holds (D1941) and the id beside it is
// public (G5); neither belongs upstream. The headers go by prefix
// (readCall) and this is what covers the BODY, which is where a run that pasted
// one would put it — and where an upstream's logs would keep it.
func callScrubs(ctx context.Context, req Request) []string {
	scrubs := []string{req.RunIDToken, req.JobIDToken}
	if b, ok := callSlipOf(ctx); ok {
		scrubs = append(scrubs, b.secret)
	}
	return scrubs
}

// slipRefusal is a refused call that carried a slip: the typed refusal
// ServeHTTP answers it with, in the shape every refusal on that path has.
//
// cause is the read the refusal was taken on, for the one refusal here that is
// a read that FAILED rather than a request this service does not read — the
// store's read of the record — and it is nil for the rest, which are answers
// about what the call itself said. It reaches the refusal's own log line and
// nothing else (refusallog.go), so the run is answered the same class sentence
// it was before this field existed.
type slipRefusal struct {
	status  int
	typ     string
	message string
	cause   error
}

// verifyCallSlip reads the slip a call presents and verifies it (DS1.6, G3, G4,
// G12, R10). It answers the binding the call was admitted under, or the refusal
// it is answered with, or neither for a call that presents no slip at all.
//
// The reading is this contract's own (oneHeader, slipSecretFromHTTP): a value
// sent twice, an id this service could not have minted, an id with no claim
// secret and a secret with no id are requests this service does not read, and
// they are refused before the database is asked anything. A call that presents
// NEITHER header is the slip-less path — not a refusal — and what that path is
// served is the same as it was before the slips existed (R9's second sentence).
//
// What a record read back must be is what the claim's own reading form asks of
// it (slipClaim, DS1.3), in the same order: THIS run's and THIS account's,
// claimed with the secret the call presented, and still inside its runtime. The
// three are ONE sentence and one status, so a caller cannot use this route to
// learn which slips exist — and only a record that passes all three is ever
// cached, because a body admitted from a refused call is a body another call
// could be decided from.
//
// The runtime is the one refusal that also ACTS: a slip whose runtime has passed
// is ENDED here (creds.SlipStore.End), so issuance stops for every later call
// and for every other reader of the database rather than only for the call that
// found it expired. A record whose secret does NOT match ends nothing,
// deliberately: the id is public and every run of the installation holds a job
// token, so ending the record of a call that presented a bad secret would be a
// way to stop a working run by knowing its id.
func (s *Server) verifyCallSlip(ctx context.Context, r *http.Request, id Identity) (*slipBinding, *slipRefusal) {
	secret, presented, err := slipSecretFromHTTP(r)
	if err != nil {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused, requestRefused + err.Error(), nil}
	}
	if len(r.Header.Values(HeaderSlip)) == 0 {
		if presented {
			// A claim secret with no slip names the secret of nothing: there is
			// no record this call could be asking about.
			return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
				requestRefused + "the call carries a " + HeaderSlipClaim + " header and no " + HeaderSlip + " header", nil}
		}
		return nil, nil
	}
	slipID, err := oneHeader(r, HeaderSlip)
	if err != nil {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused, requestRefused + err.Error(), nil}
	}
	if !printableHeaderValue(slipID, maxSlipIDBytes) {
		// A slip id this service could not have minted is a request it does not
		// read, refused BEFORE the database is asked — the claim route's own
		// rule (slipClaim), for its own reason: a lookup of every string a
		// caller sends is a lookup an operator's database should not have to
		// answer.
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
			requestRefused + "the " + HeaderSlip + " header is not one slip id", nil}
	}
	if !presented {
		// Every call after the claim presents the secret the claim answered
		// (D1941): an id alone is never enough (G3), and a call that has none
		// is a call of a shape this route does not have rather than one to
		// serve.
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
			requestRefused + "the call carries a " + HeaderSlip + " header and no " + HeaderSlipClaim + " header", nil}
	}

	now := s.now()
	sl, held := s.slips.get(slipID, now)
	if !held {
		read, found, err := s.cfg.Slips.Slip(ctx, slipID)
		if err != nil {
			// The state the slip must be read from could not be read: a refusal
			// the run halts on, never a fallback (D143).
			return nil, &slipRefusal{StatusUnavailable, ErrorStateUnavailable, "the slip could not be read", labelRead(readSlip, err)}
		}
		if !found {
			return nil, slipNotThisRunsRefusal()
		}
		sl = read
	}
	if !slipIsThisRuns(sl, id) || !sl.ClaimMatches(secret) {
		return nil, slipNotThisRunsRefusal()
	}
	if !sl.Live(now) {
		s.endSlip(ctx, slipID, "its runtime has passed")
		return nil, slipNotThisRunsRefusal()
	}
	if !held {
		// The window is measured from the READ that just happened and never
		// from the call: a put on every call would slide it, and a run that
		// calls this service as its runs do — every model call — would then
		// hold a body the record could have changed under for as long as it
		// keeps calling. Five minutes is the whole of what the spec accepts a
		// finished or revoked job keeps access for (F14), so the body is
		// re-read from the record once the window has passed.
		s.slips.put(slipID, sl, now)
	}
	// The record travels with the binding: the walk reads the run's launcher and
	// its grant off it (chain.go), and this is the reader every PROJECT run's
	// call is admitted by — so without it no project run could be served from
	// its launcher's pool at all (D3179-amended, F51, R7). It travels for a slip
	// that covers no source of the new kinds as well, and the empty grant is
	// what the walk reads as the release-behind launcher: an empty list is never
	// a grant that covers everything (CS14, contract-pools.md), so the call is
	// answered from the repository's OLD record (chain.go's chainFor), which is
	// that run's own reach and not the table's.
	record := sl
	return &slipBinding{id: slipID, owner: sl.Owner, allowed: slices.Clone(sl.Allowed), secret: secret, slip: &record}, nil
}

// verifyPersonCallSlip reads and verifies the slip a WORKSPACE's call presents
// (R3, R4, R7): verifyCallSlip for the workspace's own two headers, its own
// store and its own roster.
//
// The reading and the record's own questions are the installation's, one
// service over and for the same reasons: a value sent twice, an id this service
// could not have minted, an id with no claim secret and a secret with no id are
// requests this service does not read (refused before the database is asked
// anything), a call that presents neither header is the slip-less path and not
// a refusal (R9), and what a record must be is this run's and this account's,
// claimed with the secret presented and still inside its runtime — ONE sentence
// and one status, so the route cannot be used to learn which slips exist.
//
// **The one question this path adds is the roster, and it is added to every
// call and not only to the claim** (R3): a slip whose owner is no longer a
// `human` of the workspace's roster is refused exactly as any other slip this
// service does not serve is, because a person taken off a workspace keeps no
// reach into it — and the whole point of re-reading the roster as the node is
// re-read is that the window between the removal and the refusal is one minute
// (workspaceNodeTTL) rather than the length of a run. The address is read from
// the RECORD (creds.Slip.OwnerAddress, F11): the call holds a run identity and
// not a person's, so the record is the only thing that can say whose slip this
// is, and a slip written before that field existed carries the empty address
// and matches no roster — refused, which is the fail-closed reading (a record
// this service cannot place a person for is not one it may serve under).
//
// A roster that could not be read is NOT that refusal: it is the state class
// (D143, D2983), because a run whose person is still there must not be stopped
// by a roster nobody could read.
func (s *Server) verifyPersonCallSlip(ctx context.Context, r *http.Request, id Identity, ps personScope) (*slipBinding, *slipRefusal) {
	secret, presented, err := personSlipSecretFromHTTP(r)
	if err != nil {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused, requestRefused + err.Error(), nil}
	}
	if len(r.Header.Values(creds.PersonSlipHeader)) == 0 {
		if presented {
			return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
				requestRefused + "the call carries a " + creds.PersonSlipClaimHeader + " header and no " + creds.PersonSlipHeader + " header", nil}
		}
		return nil, nil
	}
	slipID, err := oneHeader(r, creds.PersonSlipHeader)
	if err != nil {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused, requestRefused + err.Error(), nil}
	}
	if !printableHeaderValue(slipID, maxSlipIDBytes) {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
			requestRefused + "the " + creds.PersonSlipHeader + " header is not one slip id", nil}
	}
	if !presented {
		return nil, &slipRefusal{StatusRequestRefused, ErrorRequestRefused,
			requestRefused + "the call carries a " + creds.PersonSlipHeader + " header and no " + creds.PersonSlipClaimHeader + " header", nil}
	}
	now := s.now()
	sl, held := s.slips.get(slipID, now)
	if !held {
		read, found, err := ps.Slips().Slip(ctx, slipID)
		if err != nil {
			return nil, &slipRefusal{StatusUnavailable, ErrorStateUnavailable, "the slip could not be read", labelRead(readSlip, err)}
		}
		if !found {
			return nil, slipNotThisRunsRefusal()
		}
		sl = read
	}
	if !slipIsThisRuns(sl, id) || !sl.ClaimMatches(secret) {
		return nil, slipNotThisRunsRefusal()
	}
	if !sl.Live(now) {
		s.endPersonSlip(ctx, ps, slipID, "its runtime has passed")
		return nil, slipNotThisRunsRefusal()
	}
	roster, _, err := ps.Roster(ctx)
	if err != nil {
		return nil, &slipRefusal{StatusUnavailable, ErrorStateUnavailable, "the workspace's roster could not be read", labelRead(readSlip, err)}
	}
	if !rosterListsHuman(roster, sl.OwnerAddress) {
		return nil, slipOwnerRemovedRefusal()
	}
	if !held {
		s.slips.put(slipID, sl, now)
	}
	record := sl
	return &slipBinding{id: slipID, owner: sl.Owner, allowed: slices.Clone(sl.Allowed), secret: secret, slip: &record}, nil
}

// endPersonSlip ends one WORKSPACE slip and forgets the body held for it:
// endSlip over the workspace's own store (C2's Slips), which is the store the
// record was read from. It is best-effort for endSlip's own reason.
func (s *Server) endPersonSlip(ctx context.Context, ps personScope, id, why string) {
	s.slips.forget(id)
	if err := ps.Slips().End(ctx, id); err != nil {
		s.log.Warn("credsvc: a workspace slip could not be ended", "slip", id, "why", why, "error", err)
	}
}

// slipNotThisRunsRefusal is the one answer every refusal the RECORD makes is
// given (slipNotThisRuns), in this path's shape.
func slipNotThisRunsRefusal() *slipRefusal {
	return &slipRefusal{StatusUnverified, ErrorUnverifiedRunIdentity, slipNotThisRuns, nil}
}

// slipOwnerRemoved is the sentence a call under a live slip from a person the
// roster no longer lists is refused with (R3, D3146).
//
// It names the removal, where slipNotThisRuns deliberately does not, and the
// two are apart because the check is: verifyPersonCallSlip asks the roster
// after ClaimMatches, so only a caller holding the slip's own claim secret ever
// sees this answer — the run the slip was granted to, whose operator is the one
// who needs to know a person left the workspace. The claim route's own reading
// of the same fact keeps the one sentence (personStillOnTheRoster), because a
// caller there presents a slip id before it holds any secret.
const slipOwnerRemoved = "the slip's owner is no longer on this workspace's roster"

// slipOwnerRemovedRefusal is slipOwnerRemoved in this path's shape. It halts
// the run (D143) and moves it to no other credential, which is what makes D3146
// a halt rather than a switch.
func slipOwnerRemovedRefusal() *slipRefusal {
	return &slipRefusal{StatusUnverified, ErrorSlipOwnerRemoved, slipOwnerRemoved, nil}
}

// endSlip ends one slip and forgets the body held for it. It is the service's
// own act and not a caller's — creds.SlipStore.End is reached from nowhere else
// (G10's no end route) — and it is best-effort in the way forgetRun is: a
// record that could not be ended is one the runtime cap reaches anyway, and the
// call this was decided on is refused either way.
func (s *Server) endSlip(ctx context.Context, id, why string) {
	s.slips.forget(id)
	if err := s.cfg.Slips.End(ctx, id); err != nil {
		s.log.Warn("credsvc: a slip could not be ended", "slip", id, "why", why, "error", err)
	}
}

// endEndedRunsSlip ends the slip a call presented when the record is the ENDED
// run's own: the outcome half of "issuance ends" (DS1.1's End names the run's
// outcome and the max runtime as its two callers, R10).
//
// It is the half nothing else reaches. A run that has ended makes no call this
// service would serve, so no other path ever sees its record again, and without
// this the installation would keep one node per slipped run for ever — the same
// accumulation the placement cleanup beside it exists to prevent (forgetRun).
// The runtime cap would reach the record one day; the outcome reaches it now.
//
// The RECORD decides, and not the caller: the id the call presented is read
// back, and it is ended only if it names this very run. A call cannot end
// anyone's slip by naming an id (G3, the id alone is never enough) — and a
// record whose secret this call did not present is untouched, because this path
// has verified the run's identity and not the slip's.
func (s *Server) endEndedRunsSlip(ctx context.Context, r *http.Request, ended *RunEnded) {
	ids := r.Header.Values(HeaderSlip)
	if len(ids) != 1 || !printableHeaderValue(ids[0], maxSlipIDBytes) {
		return
	}
	sl, found, err := s.cfg.Slips.Slip(ctx, ids[0])
	if err != nil {
		s.log.Warn("credsvc: an ended run's slip could not be read", "slip", ids[0], "error", err)
		return
	}
	if !found || sl.Slug != ended.Slug || sl.Run != ended.Run {
		return
	}
	s.endSlip(ctx, ids[0], "the run has ended")
}

// slipOffering narrows a call's offering to what it may be served (G12, R9).
//
// The rule is about NAMES, and it is one sentence: a credential of the secret
// grammar (secretname) belongs to a person or to the project, so it is served
// only under a slip that names it — and a call with no slip is offered none of
// them, which is the fail-closed half. Every other name a caller's list holds
// is a platform credential of the bundle's own closed key set (CredentialKey),
// which is what this service served before the slips existed and what it goes
// on serving, so the slip-less path is unchanged (R9's second sentence).
//
// A name dropped here is reported in the tried list as ReasonNotAdmitted — the
// reason the cascade already has for "this credential is not yours" — so a run
// reads a slip that does not cover it exactly as it reads a repository the
// policy does not admit it to. And when nothing is left, the refusal is the
// cascade's own: the offering arrives empty, the selection has no candidates,
// and refuseSelection answers with the tried list (one line, one status).
func slipOffering(b *slipBinding, cands []creds.Credential, notAdmitted []Tried) ([]creds.Credential, []Tried) {
	out := make([]creds.Credential, 0, len(cands))
	for _, c := range cands {
		if slipRequiresSlip(c.Name) && !b.names(c.Name) {
			notAdmitted = append(notAdmitted, Tried{Name: c.Name, Tier: wireTier(c.Tier), Reason: ReasonNotAdmitted})
			continue
		}
		out = append(out, c)
	}
	return out, notAdmitted
}

// slipRequiresSlip reports whether a credential name is one only a slip may
// serve: a per-user or project-shared name of the grammar, which is the whole
// of what "belongs to a person or to the project" means to this service (R9).
// A name outside the grammar is a bundle entry's, and the bundle's keys are a
// closed set this service already decided about.
//
// The PREFIX is the test, which is the reading the grant already holds a name
// to (checkGrantedNames, fail-closed for the same case): a name that carries
// fugaro_u_ or fugaro_p_ and does not parse — an upper-case letter, an
// ambiguous separator, no name half at all — is a name of the grammar's kind
// that this service cannot read, and one it cannot read as somebody else's is
// not thereby nobody's. Only a name with neither prefix is a bundle entry's.
func slipRequiresSlip(name string) bool {
	if _, err := secretname.Parse(name); err == nil {
		return true
	}
	return strings.HasPrefix(name, secretname.UserPrefix) || strings.HasPrefix(name, secretname.ProjectPrefix)
}

// RunScopeSource is the service's half of the run-scope contract
// (identitywire.RunScope): the claim set one verified run identity carries, and
// the storage token its bucket access is cut down to. Both are answered against
// the identity and the service's own tables and never against anything a job
// holds.
//
// It is one interface and not two functions because the two answers are one
// subject read twice: what the identity claims (RunScope) is what the storage
// token's boundary is derived from, so a deployment that could answer one and
// not the other would be a service whose git tokens and bucket access disagree
// about which repository a run is.
//
// What is declared here and not in a file of its own is the seam every reader of
// the claim set takes its answer from (github.go's callScope is the one read;
// the mint, the context mint, the Bitbucket proxy, the workflow secrets and the
// storage route all reach it through that): C-RS shipped it beside the stub that
// stood in for it, and I-RS is the task that deletes the stub, so the interface
// and the real source are one file's.
//
// It is a package-level seam rather than a field of the Server because that is
// what its consumers were written against (RS1, RS2a, RS2b, RS3 and RS6 all read
// `runScopeSource`), and it is assigned by NewServer exactly as the launcher's
// pool is (chain.go's LauncherPools) and for its reason: a process builds one
// server for the installation or the workspace it serves, so a process that
// built two would have the later one's source answer for both — no deployment
// does, and a test builds one per fixture.
type RunScopeSource interface {
	// RunScope answers the claim set the verified run identity carries (RS1,
	// RS7). The zero RunScope is the fail-closed answer: a reader that finds it
	// refuses nothing and falls back to the identity's own row (callScope), so
	// an identity whose claims are absent is served the release-behind answer
	// rather than served its own repository by default.
	RunScope(Identity) identitywire.RunScope
	// StorageToken answers the run's downscoped storage token and the prefixes
	// it reaches (RS3), or an error that is the SERVICE's failure — a boundary
	// that could not be drawn — and never a decision about the caller.
	StorageToken(context.Context, identitywire.RunScope) (identitywire.StorageTokenAnswer, error)
}

// serverRunScope is the source a deployment serves with: the claim set a
// verified run identity carries, and the storage token the service mints for it
// (C-RS, I-RS).
//
// It decides nothing of its own: every answer is read off the identity the
// service verified (the fw, fpu and fpj claims RS7 mints) and off the
// deployment's own tables, which is the whole point of the contract — the
// service used to answer a run by the job account it called from, and a profile
// job's account names no repository, no workflow and no forge at all.
type serverRunScope struct{ s *Server }

// The source is a source: a compile-time check, so a change to the interface
// fails here rather than in the five routes that read it.
var _ RunScopeSource = serverRunScope{}

// runScopeSource is the source this process answers with. It is assigned in
// NewServer and never read before one exists: a service that serves no call has
// no source, and every reader of it (callScope, workflowOf) runs past
// ServeHTTP's verification.
var runScopeSource RunScopeSource

// RunScope answers the claim set the identity carries, or the ZERO claim set
// where it carries none — and the two are different facts with different
// answers, which is the whole of this method.
//
// An identity that carries all three of RS7's claims (the workflow, the purpose
// and the profile job) is answered its claim set: the repository is the
// identity's own slug, the forge comes from the identity's signed name where it
// carries one and the deployment's table otherwise, the context repositories
// are the fcr claim's, and the workflow, the purpose and the job are the
// identity's.
//
// An identity that carries NONE of them is answered the zero scope, and that is
// the release-behind path rather than an empty answer: callScope reads the zero
// scope as "this launcher named no claim set" and answers the call from the
// calling job account's own row, which is exactly what every call of the release
// behind was served before the claims existed (D3602, the update's in-flight
// rule).
//
// An identity that carries SOME of them is answered the zero scope too, and
// that is the one place this method is deliberately lossy: RunScope.Validate
// refuses a claim set that names some fields and not the others, so answering
// the partial set would refuse every call of every launch that names a workflow
// and a purpose but no profile job — which is every launch of THIS release
// until J3 targets a profile job — where answering the zero scope serves them
// exactly as the release behind is served. Neither is a guess: nothing is
// completed from the identity's slug, and the day a launcher names all three the
// full claim set is what the service answers by.
//
// The forge is read off the identity's own signed name where it carries one and
// off the deployment's table where it does not (ResolveRepo, R1), and it is
// never read off the run scope's `repo` claim, which stays a slug by contract
// (F5): the canonical `provider/owner/name` is the identity's signed claim or
// the installation's own word, and in neither case a caller's typed text. A
// repository neither the claim nor the table answers — or one whose provider
// this contract has no forge for — answers the empty forge, which Validate
// refuses, and the refusal is the mint's and the proxy's own (mintWrongForge):
// a repository this service cannot place is one it cannot choose a credential
// for.
func (src serverRunScope) RunScope(id Identity) identitywire.RunScope {
	if id.Workflow == "" || id.Purpose == "" || id.ProfileJob == "" {
		return identitywire.RunScope{}
	}
	return identitywire.RunScope{
		Repo:         id.Slug,
		Forge:        src.forge(id),
		Workflow:     id.Workflow,
		ContextRepos: id.ContextRepos,
		Purpose:      identitywire.Purpose(id.Purpose),
		// The Claude account is left absent, and absent is the honest answer
		// for every launcher of this release: the claim is the launcher's word
		// about which of a repository's accounts the run goes out on
		// (model-credentials-routing), no launcher names one yet, and
		// identitywire's own field documents the absence as a value rather
		// than a wrong answer.
		Job: id.ProfileJob,
	}
}

// forge answers the forge one repository lives on, out of the identity's own
// signed name where it carries one and the deployment's table where it does
// not: the provider segment of the canonical `provider/owner/name` either
// answers (config.Providers' two spellings, C-RS's two forges).
func (src serverRunScope) forge(id Identity) identitywire.Forge {
	canonical, err := ResolveRepo(id.Repo, id.Slug, installationRepos(src.s), false)
	if err != nil {
		return ""
	}
	provider, _, ok := strings.Cut(canonical, "/")
	if !ok {
		return ""
	}
	switch provider {
	case gitprov.KindGitHub:
		return identitywire.ForgeGitHub
	case gitprov.KindBitbucket:
		return identitywire.ForgeBitbucket
	}
	return ""
}

// StorageToken mints the run's downscoped storage token over the repository its
// claim set names, and answers the prefixes it reaches — the contract's own
// derivation of them (identitywire.StoragePrefixes), which is the list the
// runner holds the answer to (RS4).
//
// Every failure here is the SERVICE's: no bucket is configured over, the claim
// set names no repository, the credentials account's own token could not be
// read, or the security token service refused the exchange. None of them is a
// decision about the caller, which is why the route answers all of them as a
// fault a run halts on (ErrStorageTokenUnavailable) and never as a refusal the
// run could act on by asking again with something else.
func (src serverRunScope) StorageToken(ctx context.Context, scope identitywire.RunScope) (identitywire.StorageTokenAnswer, error) {
	bucket := src.s.cfg.RunsBucket
	if bucket == "" {
		return identitywire.StorageTokenAnswer{}, fmt.Errorf("%w: %s", ErrStorageTokenUnavailable, storageNoBucket)
	}
	if scope.Repo == "" {
		return identitywire.StorageTokenAnswer{}, fmt.Errorf("%w: %s", ErrStorageTokenUnavailable, storageNoCallerSlug)
	}
	tok, err := src.s.mintStorageToken(ctx, bucket, scope.Repo)
	if err != nil {
		return identitywire.StorageTokenAnswer{}, err
	}
	if tok == nil || tok.AccessToken == "" {
		return identitywire.StorageTokenAnswer{}, ErrStorageTokenUnavailable
	}
	return identitywire.StorageTokenAnswer{
		Token:     tok.AccessToken,
		ExpiresAt: tok.Expiry,
		Prefixes:  identitywire.StoragePrefixes(scope.Repo),
	}, nil
}
