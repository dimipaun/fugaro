// The daemon's own identity at the installation's credentials service (F19 and
// O2 of docs/forge-labels): the account the service's orchestrator class
// admits, and the one mint the daemon's two callers of that service present —
// the label route (orchestrator_labels.go's seams) and the merge mint (E16,
// D2049; installed on the providers the triage opens, E10b).
//
// The service's class is a list of accounts AND an audience (credsvc's
// VerifyOrchestrator): the token has to be minted for the service's own URL and
// has to say, in its email claim, that the daemon's account is the one it was
// minted as. The operator's own credential gives neither, so the daemon mints
// an IMPERSONATED token — impersonate.IDTokenSource over the operator's
// application-default credentials, with the account as the target principal,
// the URL as the audience, and IncludeEmail because an impersonated
// service-account token carries no email claim without it (the claim
// personid.go's mint names for the same reason).
//
// The account is the installation module's own (orchestrator.tf, through
// infra.OrchestratorAccountID), derived from the local config's project the way
// `fugaro doctor`'s orchestrator-identity check derives it — and derived only
// where the installation's own tfvars carry the orchestrator block
// (orchestratorBlockHeld), because the account exists only there: the module
// creates it under the block's switch and nothing else does. The URL is the one
// `fugaro update` published into that config
// (localcfg.Config.CredentialsService), which is the same string the module
// renders into the service's own environment as its audience. Reading the URL
// from anywhere else would be a token minted for an audience no revision
// answers to; deriving the account from the project alone would be a daemon
// impersonating an address no project holds, once per cycle, for ever.
//
// The installation grants nobody `actAs` on that account (orchestrator.tf's
// "Nothing is granted actAs on it"), and grants the operators — and only them —
// `roles/iam.serviceAccountTokenCreator` on it
// (orchestrator.tf's fugaro_orchestrator_token_creator, applied by `fugaro
// update`): the daemon runs on an operator's machine and mints its ID token as
// the account, which that role allows. It also lets an operator act as an
// account holding signJwt on the budget signer (always-on-orchestrator.md
// section 4.3). So a mint that is refused
// is a NAMED refusal that says what to run, and never a daemon that labels
// nothing without saying why.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// orchestratorIdentity is the daemon's identity at the installation's
// credentials service: the account it is and the URL its token is minted for.
//
// The two travel together because every caller needs both — the account is what
// the service's orchestrator class holds and the URL is the audience its gate
// requires — and an identity that carried one without the other would be a
// caller minting a token no revision answers to, or one the class refuses
// whoever presented it.
type orchestratorIdentity struct {
	account string
	url     string
}

// none reports whether this installation gave the daemon nothing to present: no
// account to mint as, or no service to present it to. Both halves arrive from
// the installation's own records (orchestratorIdentityOf), and either can be
// absent — a project whose local config names no credentials service, or one
// whose installation holds no orchestrator block, runs a daemon exactly as it
// did before this identity existed.
func (id orchestratorIdentity) none() bool { return id.account == "" || id.url == "" }

// orchestratorIdentityOf derives the daemon's identity from the installation's
// own records. It is the one place both halves are read, so a caller cannot
// mint for one project's account and present to another project's service.
//
// The account half is read from TWO records and not from the project alone: the
// account the service's class admits is the one the installation module creates
// from its orchestrator block, so an installation whose local config names a
// credentials service but whose tfvars hold no block has no account to be, and
// the identity is incomplete (none) — which is the answer a daemon has to get
// right rather than an account name it composes anyway, because what follows
// from composing one is a gcloud impersonation of an address no project holds,
// run on every tick and refused every time (orchestratorBlockHeld).
func orchestratorIdentityOf(lc *localcfg.Config) orchestratorIdentity {
	var id orchestratorIdentity
	if lc == nil {
		return id
	}
	if lc.CredentialsService != nil {
		id.url = lc.CredentialsService.URL
	}
	if lc.GCPProject != "" && orchestratorBlockHeld(lc.GCPProject) {
		id.account = infra.OrchestratorAccountID + "@" + lc.GCPProject + ".iam.gserviceaccount.com"
	}
	return id
}

// orchestratorBlockHeld reports whether the installation this machine holds
// records the resident orchestrator's block, which is the one record that says
// the daemon's account exists: the installation root's own
// terraform.tfvars.json, read from the workdir `fugaro update` plans it in
// (infra.OrchestratorRecorded, the reader beside the carry that keeps the block
// across an update).
//
// Read from the file rather than assumed from the local config, because the
// block's presence is the installation's own statement and the config's project
// is not: a project ID says nothing about whether a daemon account was created
// under it. The local config is the record of the SERVICE (its URL, published
// by `fugaro update`), and the block is the record of the ACCOUNT — the two
// halves of one identity, each from where it is really written. The block is
// written by `fugaro update` (update_orchestrator.go) and by nothing else, so
// an installation holds it exactly when an update that could carry one has run —
// and an installation that cannot (no credentials service, no Firebase backend)
// is unchanged by this identity existing.
//
// Every way of not holding it is one answer here — a project that is not a
// project ID, a machine that holds no workdir for it, a document this program
// cannot read, a document with no block or a null one — for the reason the
// derivation above gives: what the daemon would otherwise be is an impersonation
// of an account no project holds. What a daemon on such an installation does is
// then nothing, and says nothing about it: no label seams, no client, no merge
// mint, and no line each tick, which is the state an installation with no
// credentials service is in for ever (orchestratorLabelSeams).
func orchestratorBlockHeld(project string) bool {
	dir, err := infra.InstallationWorkdir(os.Getenv, project)
	if err != nil {
		return false
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		return false
	}
	held, err := infra.OrchestratorRecorded(vars)
	if err != nil {
		return false
	}
	return held
}

// orchestratorIdentityToken is the one seam both of the daemon's callers of the
// credentials service take their identity from: a function that mints this
// daemon's own token, ready to be handed to creds.ServiceLabeler and to
// creds.ServiceMergeMint, whose IDToken fields are exactly this shape.
//
// nil is the answer for an identity that is incomplete (none), and it is not a
// silent skip: a caller that gets nil builds no host at all rather than a host
// whose every call would be refused, which is the state an installation with no
// credentials service is in for ever (R7's direction). A mint that FAILS is a
// different thing and is never swallowed here — it travels back to the caller
// as orchestratorIDToken's own refusal, which names what to run.
func orchestratorIdentityToken(id orchestratorIdentity) func(context.Context) (string, error) {
	if id.none() {
		return nil
	}
	return func(ctx context.Context) (string, error) { return orchestratorIDToken(ctx, id) }
}

// orchestratorIDToken is that mint: the daemon's own Google ID token for the
// installation's credentials service, minted as the daemon's account.
//
// It mints in-process from the operator's own application-default credentials,
// through impersonate.IDTokenSource: that library exchanges the person's
// credential for the daemon's account at iamcredentials generateIdToken, with
// the audience and the email claim the service's class requires. No gcloud
// binary, no PATH and no gcloud login is involved — the one credential it reads
// is the operator's own `gcloud auth application-default login`, the same one
// every other Google call the CLI makes uses.
//
// It is a package variable so a test replaces it: no test mints a real
// credential, and no value this returns or refuses with reaches an error, a log
// line or an output.
var orchestratorIDToken = func(ctx context.Context, id orchestratorIdentity) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, reviewIdentityTimeout)
	defer cancel()
	src, err := orchestratorIDTokenSource(cctx, id)
	if err != nil {
		if serr := orchestratorSessionRefusal(cctx, id, err); serr != nil {
			return "", serr
		}
		// One refusal names the one login that answers both a machine with no
		// application-default credentials and a source that could not be built
		// from them; the impersonation's own refusal is the other, below.
		if errors.Is(err, errOrchestratorNoADC) {
			return "", userErr("the daemon needs Google application-default credentials and this machine has none: run `gcloud auth application-default login`")
		}
		return "", userErr("the daemon could not build its identity mint from this machine's Google credentials: run `gcloud auth application-default login`")
	}
	tok, err := src.Token()
	if err != nil {
		if serr := orchestratorSessionRefusal(cctx, id, err); serr != nil {
			return "", serr
		}
		return "", userErr("the daemon's own Google ID token could not be minted as %s for the installation's credentials service at %s, and the service admits that identity and no other: run `gcloud auth application-default login` on the machine the daemon runs on, and, if the impersonation itself is what was refused, your Google account is not one of the installation's operators, who are the only members `fugaro update` grants roles/iam.serviceAccountTokenCreator on that account: add it to the operators and run `fugaro update`",
			pluginwire.Printable(id.account), safetext.Field(id.url))
	}
	t := strings.TrimSpace(tok.AccessToken)
	if t == "" || len(t) > reviewIdentityMaxBytes || !reviewPrintableToken(t) {
		return "", userErr("the daemon's own Google ID token could not be minted as %s: no usable token was answered, so run `gcloud auth application-default login`", pluginwire.Printable(id.account))
	}
	return t, nil
}

// orchestratorSessionRefusal is a failed mint in the words of one signed in with
// `fugaro login`, whom gcloud's command would not help; nil without a session.
// IAM's refusal is told by the library's words: it returns no typed error.
func orchestratorSessionRefusal(ctx context.Context, id orchestratorIdentity, cause error) error {
	s := googlecred.For(orchestratorInstallationProject(id.account))
	if s == nil {
		return nil
	}
	_, err := s.TokenSource(ctx).Token()
	switch {
	case errors.Is(err, personsession.ErrSignInAgain):
		return userErr("the daemon is not signed in: run fugaro login on this machine")
	case err != nil:
		return remote(fmt.Errorf("the daemon's sign-in could not be renewed: %w", err))
	case !strings.Contains(cause.Error(), "impersonate: status code 403"):
		return remote(fmt.Errorf("the daemon's identity token could not be minted: %s", oneLineCLI(cause.Error())))
	}
	return userErr("your sign-in could not act as the daemon's account: that needs an admin's `gcloud auth application-default login`")
}

// orchestratorADCScope is the scope the base credentials are looked up with: the
// cloud-platform scope impersonate's own default client is built with, because
// all this credential does is call iamcredentials to mint the daemon's token.
const orchestratorADCScope = "https://www.googleapis.com/auth/cloud-platform"

// errOrchestratorNoADC is the answer when the machine holds no
// application-default credentials at all. It is one named refusal (the login to
// run) and is distinct from a mint the impersonation refused, which is the
// operators' grant rather than the login.
var errOrchestratorNoADC = errors.New("the machine holds no Google application-default credentials")

// orchestratorDefaultCredentials and orchestratorImpersonatedIDToken are the two
// seams the token source is built through, so that a test drives the real
// composition with no credential and no network: the first is
// golang.org/x/oauth2/google's own lookup — the same order as the rest of the
// CLI — and the second is impersonate.IDTokenSource.
var (
	orchestratorDefaultCredentials  = google.FindDefaultCredentials
	orchestratorImpersonatedIDToken = impersonate.IDTokenSource
)

// orchestratorIDTokenSource builds the impersonated ID token source the mint
// reads a token from: impersonate.IDTokenSource over the operator's own
// application-default credentials, for the daemon's account and the service's
// URL. The client is orchestratorBaseClient's, so the iamcredentials call is
// bounded exactly as the gcloud child it replaces was.
//
// A machine with no application-default credentials is errOrchestratorNoADC,
// and it is the only error this distinguishes: everything else is the
// impersonation's own refusal, which the caller writes its own sentence for.
func orchestratorIDTokenSource(ctx context.Context, id orchestratorIdentity) (oauth2.TokenSource, error) {
	if s := googlecred.For(orchestratorInstallationProject(id.account)); s != nil {
		// No quota project: a session's account is the installation's own.
		return orchestratorImpersonatedIDToken(ctx, orchestratorIDTokenConfig(id),
			option.WithHTTPClient(orchestratorBaseClient(ctx, s.TokenSource(context.WithoutCancel(ctx)), "")))
	}
	creds, err := orchestratorDefaultCredentials(ctx, orchestratorADCScope)
	if err != nil {
		return nil, errOrchestratorNoADC
	}
	return orchestratorImpersonatedIDToken(ctx, orchestratorIDTokenConfig(id), option.WithHTTPClient(orchestratorBaseClient(ctx, creds.TokenSource, orchestratorQuotaProject(id, creds))))
}

func orchestratorIDTokenConfig(id orchestratorIdentity) impersonate.IDTokenConfig {
	return impersonate.IDTokenConfig{Audience: id.url, TargetPrincipal: id.account, IncludeEmail: true}
}

// orchestratorQuotaProjectHeader is the header a Google API call carries to
// name the project billed for it.
const orchestratorQuotaProjectHeader = "X-Goog-User-Project"

// orchestratorQuotaProjectEnv is the environment variable that names a quota
// project, read in the same order the Google transport reads it.
const orchestratorQuotaProjectEnv = "GOOGLE_CLOUD_QUOTA_PROJECT"

// orchestratorQuotaProject is the project the mint's iamcredentials call is
// billed against: the installation's own project first — the one the daemon's
// account lives in, and the same precedence internal/backend/gcp gives the rest
// of the CLI with option.WithQuotaProject — then GOOGLE_CLOUD_QUOTA_PROJECT,
// then the application-default credentials file's own `quota_project_id`.
//
// It has to be set by hand because impersonate's client is handed in through
// option.WithHTTPClient, which htransport returns unchanged: the header its own
// transport would have filled from those three sources never leaves, and an
// end-user credential with no quota project is a call iamcredentials refuses —
// in words that read like the operators' TokenCreator grant being missing,
// which is a different fault with a different fix.
func orchestratorQuotaProject(id orchestratorIdentity, creds *google.Credentials) string {
	if project := orchestratorInstallationProject(id.account); project != "" {
		return project
	}
	if project := os.Getenv(orchestratorQuotaProjectEnv); project != "" {
		return project
	}
	if creds == nil {
		return ""
	}
	var v struct {
		QuotaProject string `json:"quota_project_id"`
	}
	if err := json.Unmarshal(creds.JSON, &v); err != nil {
		return ""
	}
	return v.QuotaProject
}

// orchestratorInstallationProject is the project the daemon's account lives in,
// read from the one address the installation module creates it at
// (`<account-id>@<project>.iam.gserviceaccount.com`): the identity carries the
// account and not the project, because the account is the record the service's
// class holds and the project is only ever a part of it.
func orchestratorInstallationProject(account string) string {
	at := strings.IndexByte(account, '@')
	if at < 0 {
		return ""
	}
	project, ok := strings.CutSuffix(account[at+1:], ".iam.gserviceaccount.com")
	if !ok {
		return ""
	}
	return project
}

// orchestratorTransportBase is the transport the mint's client carries under
// the credential and the context stamp. nil is the network; a test replaces it
// with one that never answers, to drive the real impersonate.IDTokenSource to
// its deadline with no Google call.
var orchestratorTransportBase http.RoundTripper

// orchestratorBaseClient is the client the impersonation call runs on, and both
// halves of its bound live here: the request's context, and the client's
// Timeout. impersonate builds its request with http.NewRequest and never
// applies the context it was handed (idtoken.go), so a context the daemon
// cancelled — a shutdown — would not stop the call unless the transport stamps
// it onto each request; Timeout is the backstop under that, for a transport
// that ignores the request's context. The transport also carries the quota
// project, which the client option that handed us the credentials cannot.
func orchestratorBaseClient(ctx context.Context, ts oauth2.TokenSource, quotaProject string) *http.Client {
	return &http.Client{
		Transport: orchestratorRequestContext{
			ctx:          ctx,
			quotaProject: quotaProject,
			base:         &oauth2.Transport{Source: ts, Base: orchestratorTransportBase},
		},
		Timeout: reviewIdentityTimeout,
	}
}

// orchestratorRequestContext is the transport that gives the impersonation
// library's request the context its own http.NewRequest threw away, so the
// daemon's deadline and cancellation reach the call, and stamps the quota
// project the header the client option would have set.
type orchestratorRequestContext struct {
	ctx          context.Context
	quotaProject string
	base         http.RoundTripper
}

func (t orchestratorRequestContext) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(t.ctx)
	if t.quotaProject != "" {
		req.Header.Set(orchestratorQuotaProjectHeader, t.quotaProject)
	}
	return t.base.RoundTrip(req)
}

// credsMergeMint adapts the credentials service's merge mint to the shape a
// provider takes, which is the whole of why this type exists: gitprov sits
// below internal/creds and cannot import it (gitprov/merge.go's MergeMinter
// says so), and the two method sets are the same call in two spellings —
// creds.MergeToken, which carries the repository the service minted for, and
// the token and its expiry a provider's ready and merge calls take.
type credsMergeMint struct{ m creds.MergeMinter }

var _ gitprov.MergeMinter = credsMergeMint{}

func (a credsMergeMint) MintMerge(ctx context.Context, repo string, pr int, headSHA string) (string, time.Time, error) {
	tok, err := a.m.MintMerge(ctx, repo, pr, headSHA)
	if err != nil {
		return "", time.Time{}, err
	}
	return tok.Token, tok.ExpiresAt, nil
}

// orchestratorUseMergeMint installs the gated merge mint on the provider a
// repository was opened with (E10b, E16/D2049): the credential that provider's
// ready and merge calls are made with is the service's mint, presented with the
// daemon's own identity — the same seam the label route uses, and the reason
// both halves of this file are one file.
//
// What it does NOT install is as much of the rule as what it does. A provider
// that is exempt from the mint (Bitbucket: its host has no App for a bypass
// list to refuse, gitprov's MintExempt) does not implement MergeMintSetter and
// is left exactly as it was; and a repository this installation records no
// GitHub App ID for gets no mint either, because the mint would sign as an App
// nobody named — such a provider's merge refuses with ErrNoMergeMint, which is
// the truthful answer, rather than a call the service refuses one round trip
// later.
func orchestratorUseMergeMint(p gitprov.Provider, env *cloudEnv, repo string, id orchestratorIdentity) {
	setter, ok := p.(gitprov.MergeMintSetter)
	if !ok {
		return
	}
	token := orchestratorIdentityToken(id)
	if token == nil {
		return
	}
	appID := ""
	if env != nil {
		if r, ok := env.localRepo(repo); ok {
			appID = r.GitHubAppID
		}
	}
	if appID == "" {
		return
	}
	setter.UseMergeMint(credsMergeMint{&creds.ServiceMergeMint{
		URL: id.url, AppID: appID, IDToken: token,
	}})
}
