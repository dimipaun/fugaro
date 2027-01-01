package credsvc

// The GitHub read mint: a PERSON asks this service for a READ-ONLY GitHub
// installation token, and the service mints it from the App key its bundle
// holds. It is the GitHub half of BB4's read mint, and the answer to the one
// thing a person's GitHub read could not do without it: a person's machine
// holds no App key (C2.2, D145), so `fugaro coordinator show` on a GitHub pull
// request had nothing to mint with and, before this route, asked for the App's
// ID and key out of its own environment.
//
// It is bitbucket.go's route with the credential changed, and the four things
// that make that route what it are this one's too:
//
//   - The caller is a PERSON, the coordinator or the orchestrator, and nobody else. The
//     coordinator is admitted as a class of its own (VerifyReadCaller) and
//     minted CoordinatorTokenPermissions, never the person set; the orchestrator
//     is too, with OrchestratorReadTokenPermissions. VerifyPersonCaller is C3.9f's
//     mechanism against the installation's people list, and the route is
//     answered ahead of RequestFromHTTP for the reason the verify route is:
//     a person holds no run identity, and the shared parse refuses a call that
//     has none. A caller that presents one anyway is refused by name.
//   - The permissions are the caller's class set and this service adds none:
//     a person's is github.PersonReadTokenPermissions, the coordinator's its own
//     (github.CoordinatorTokenPermissions). The person's is contents, pull requests and metadata,
//     read. It carries the coordinator's two because this one route is also what
//     a person's `coordinator show` reads a pull request with, and contents: read
//     because the route serves the launcher's read of a repository's own
//     fugaro.yaml at a ref as well (D915, task A0 of
//     docs/run-without-checkout/implementation-plan.md) — so the reach is a set
//     of its own rather than the coordinator's widened, and the coordinator's
//     constant does not move. The set is asked for by name rather than derived
//     from the caller, which is what makes "this route never mints a write" a
//     property of one constant and not of a check.
//   - The key that signs is the bundle's and nothing else. A bundle with no App
//     key is a refusal and never a fallback to a key the caller may hold.
//   - The App ID is the project's own record of the repository, and it is not
//     a secret: the mint route's own answer (github.go). A call MAY name one
//     and is then minted as it, which is what a caller holding the project's
//     configuration still does; a call that names none is answered from the
//     record the installation publishes for its repositories
//     (Config.RepoAppIDs, read out of FUGARO_GITHUB_APP_IDS), so a machine that
//     holds no configuration for the repository can still read its Dockerfile.
//     A caller that names the wrong App ID makes GitHub refuse the JWT and the
//     mint fails; it cannot make the service sign with another App's key,
//     because the key is the bundle's.
//
// Why an App ID at all, and why the record is a table and not a member per
// repository: a GitHub App mint is signed AS an App, so the number is not
// optional to GitHub, and the service's environment holds none — Global
// Constraint 12 keeps this service's Terraform member count where it is. One
// variable carrying a table is a deployment fact like FUGARO_JOB_ACCOUNTS,
// never a member per repository, so adding or removing a repository is not a
// Terraform change.
//
// The route names ONE repository, and the service resolves it through the
// installation's own inventory: a repository this installation does not hold is
// refused BY NAME, and a canonical name this code cannot read is refused rather
// than guessed at. What it refuses is a token for a repository the installation
// has not onboarded — never a token whose reach is narrower: the token is scoped
// by GitHub to the repository the mint names, and the reach it carries is the
// permission set above.
//
// The mint goes to api.github.com and to nothing else (github.MintInstallationToken
// with no BaseURL override), exactly as the run mint does: a root a caller could
// name would be the App credential's destination chosen by the caller.
//
// Every act of it is audited once through C1.13's auditor (audit.go,
// PurposeGitHubRead, no tier): the line names the person who asked and the
// repository the token was for, and it carries no run and no job, because the
// caller is neither (callerWithoutJobPurpose, repositoryOnlyPurpose). A mint
// whose line cannot be written hands the token to nobody (D143).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// GitHubReadPath is the path a person asks for a read-only GitHub installation
// token on. It is not an Anthropic path: the request and the answer are this
// service's own contract, and it is served ahead of the shared request parse
// (ServeHTTP) because its caller holds no run identity.
//
// github.ServiceReadPath is the same path spelled by the client that calls it,
// and TestGitHubReadRouteNamesTheClientPath holds the two to each other, so a
// rename of either cannot quietly move the route.
const GitHubReadPath = "/v1/github/read-token"

// PersonActionsTokenPath is the read mint's second route (D5417): the same
// body, answer and admission, minted `actions: read` alone for a launch's
// read of CI. The coordinator is refused; a run has ActionsTokenPath.
const PersonActionsTokenPath = "/v1/github/person-actions-token"

// GitHubReadRequest is a read mint's body: the one repository the token is
// asked for, in the installation's own spelling ("owner/name"), and the App ID
// the mint's JWT is signed as.
//
// It is two fields and it is two on purpose. There is no permission field, no
// repository-list field and no API-root field: the permissions are this
// service's constant (github.PersonReadTokenPermissions), the token is scoped
// to the one repository named here and to no other, and the endpoint the mint
// goes to is api.github.com and nothing a caller can move. A body that carries
// any of them is refused by the strict decoder rather than read for the fields
// it does know (Convention 6), which is what makes "no caller can widen this
// mint" a property of the route and not a check inside it.
//
// AppID is the mint route's own field for the mint route's own reason: it is
// the one thing a GitHub App mint needs that is not a secret. It is OPTIONAL,
// and a call that names none is minted as the App ID this project records for
// the repository (serviceAppID) — the caller then has to record nothing, and a
// read works from a machine that holds no configuration for the repository at
// all. A call that names one is minted as that one, exactly as it always was,
// and it is validated to the App ID shape here so a body that names something
// that is not an App is refused by this service rather than by GitHub.
type GitHubReadRequest struct {
	Repository string `json:"repository"`
	AppID      string `json:"app_id,omitempty"`
}

// GitHubReadResponse is the read mint's answer: the token, when it expires, and
// the repository it was minted for.
//
// Repository is the repository the CALLER named, in the same "owner/name"
// spelling the request carried — not the canonical name a mint's answer carries
// (MintResponse.Repository), for the reason bitbucket.go's answer gives: here
// the caller named the repository, and the answer's field is what the client
// checks its own request against before it uses the token. A caller that asked
// for one repository and was answered about another has been handed a token it
// must not use.
//
// Token is the credential's value and the reason this endpoint exists. Nothing
// in this package logs it, and a caller must not either.
type GitHubReadResponse struct {
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
	Repository string    `json:"repository"`
	// AppSlug is the App's name, for the orchestrator alone: it tells Fugaro's own
	// pull requests by it. Empty where GitHub did not answer.
	AppSlug string `json:"app_slug,omitempty"`
}

// The GitHub read mint's own refusals. They are sentinels so a test and a reader
// can tell them apart, and every one is a sentence written here: GitHub's own
// answer never reaches a caller, because the request that failed carried the
// App's JWT.
var (
	// ErrGitHubReadBadRequest is a call whose body is not this contract's: not
	// one JSON object of two fields, a repository that is not "owner/name", or
	// an App ID that is not 1 to 20 digits.
	ErrGitHubReadBadRequest = errors.New("credsvc: the GitHub read mint call is not one this service reads")
	// ErrGitHubReadUnknownRepository is a repository this installation's
	// inventory does not hold. It is answered by name and never guessed at: the
	// list of repositories this route may be asked about is the installation's
	// own.
	ErrGitHubReadUnknownRepository = errors.New("credsvc: the repository is not one of this installation's")
	// ErrGitHubReadNoAppKey is a bundle that holds no GitHub App key. It is the
	// fail-closed case the mint's own plan amendment names (D143): a service
	// that minted without one, or fell back to a key the caller holds, would be
	// indistinguishable from a broken installation.
	ErrGitHubReadNoAppKey = errors.New("credsvc: the credentials bundle holds no GitHub App key")
	// ErrGitHubReadBadAppKey is a bundle whose App key is not a private key this
	// code can sign with.
	ErrGitHubReadBadAppKey = errors.New("credsvc: the credentials bundle's GitHub App key is not a usable private key")
	// ErrGitHubReadNoAppID is a repository the project records no GitHub App
	// ID for, and a call that named none: the mint is signed as an App, so
	// there is nothing to sign it as. It is the project's own missing fact and
	// never the call's — the fix is to record it for the repository (its
	// `github_app_id` in the project's config, which the installation publishes
	// to this service), which is what makes it a class of its own beside the
	// bundle's own state.
	ErrGitHubReadNoAppID = errors.New("credsvc: the project records no GitHub App ID for this repository")
	// ErrGitHubReadGitHub is GitHub refusing the mint, or the call to it
	// failing.
	ErrGitHubReadGitHub = errors.New("credsvc: GitHub did not mint an installation token")
	// ErrGitHubReadUnaudited is a token GitHub granted and C1.13's auditor could
	// not record. The token exists at GitHub and reaches nobody: this service
	// will not hand out a credential it could not write a line for (D143).
	ErrGitHubReadUnaudited = errors.New("credsvc: the GitHub read mint could not be audited, so no installation token was issued")
)

// bodyRepo is one repository a route took from a request body: the canonical
// name the project's policy speaks ("github/owner/name"), the slug its runs are
// keyed by (task.Slug, the one derivation the launcher, the runner and this
// service share), and the two path segments the host's API addresses it by.
//
// It is derived from the request's own "owner/name" text and not from any
// table, which is what lets a repository covered only by an allow_repos glob be
// served at all (D3741).
type bodyRepo struct {
	canonical string
	slug      string
	owner     string
	name      string
}

// bodyRepoOf resolves one repository a request body named for the provider kind
// the route serves. It reports false for a name that is not an "owner/name"
// this program reads, in which case the route answers with its own
// unknown-repository refusal rather than guessing a repository out of it.
func bodyRepoOf(kind, repo string) (bodyRepo, bool) {
	canonical, err := projectpolicy.Canonical(kind, repo)
	if err != nil {
		return bodyRepo{}, false
	}
	slug, err := task.Slug(kind, repo)
	if err != nil {
		return bodyRepo{}, false
	}
	_, rest, ok := strings.Cut(canonical, "/")
	if !ok {
		return bodyRepo{}, false
	}
	owner, name, ok := strings.Cut(rest, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return bodyRepo{}, false
	}
	return bodyRepo{canonical: canonical, slug: slug, owner: owner, name: name}, true
}

// bodyRepoPolicy reads the project's published allow_repos for one body call,
// and whether a policy is published at all.
//
// It is R3's reading and not identity_scope.go's policyAllow: an unreadable
// policy is a *ScopeFault, the service's own failure, and is answered as
// unavailable; no policy at all is (nil, false) and leaves the route on the
// installation's table (R5, phase 1). The two are deliberately not one answer,
// for the reason the launch scope gives: a policy that cannot be read is the
// service's failure and never a verdict about the call.
func bodyRepoPolicy(ctx context.Context, policy PolicyReader) (*projectpolicy.Policy, error) {
	if policy == nil {
		return nil, nil
	}
	p, found, err := policy.Shared(ctx)
	switch {
	case err != nil:
		return nil, &ScopeFault{What: "the project's published policy (" + projectpolicy.PathShared() + ")", Err: err}
	case !found:
		return nil, nil
	}
	return p, nil
}

// bodyRepoAdmitted reports whether the project serves one repository a body
// route named (D3741). The published allow_repos is the whole gate and is
// re-read per call, so a repository removed from it stops being served within
// the policy read's freshness (R3). A project that published no policy serves
// nothing: the installation's table was phase 1's fallback and is gone (T8,
// R5), and a name nothing published admits must not be served.
func bodyRepoAdmitted(allow []string, published bool, r bodyRepo) bool {
	return published && projectpolicy.AdmitRepo(allow, r.canonical)
}

// admittedBodyRepo resolves and judges one repository a body route named, in
// one call: bodyRepoOf's resolution, bodyRepoPolicy's read and
// bodyRepoAdmitted's verdict.
//
// It answers (r, admitted, fault): fault is a *ScopeFault the route answers as
// the service's own failure, admitted false is the route's own
// unknown-repository refusal, and neither is read for a name this code cannot
// resolve at all (bodyRepoOf false), which needs no policy read.
func admittedBodyRepo(ctx context.Context, policy PolicyReader, kind, repo string) (bodyRepo, bool, error) {
	r, ok := bodyRepoOf(kind, repo)
	if !ok {
		return bodyRepo{}, false, nil
	}
	p, err := bodyRepoPolicy(ctx, policy)
	if err != nil {
		return bodyRepo{}, false, err
	}
	// A GitHub repository is in no project, so no resolver is needed.
	return r, p != nil && bodyRepoAdmitted(p.AllowRepos, true, r), nil
}

// bodyRepoFault is err as the *ScopeFault a body route answers as the
// service's own failure, and nil where it is a refusal of the call. The one
// branch every body route takes on a repository that could not be resolved
// reads it, so "a policy that could not be read is unavailable" is one rule
// and not five.
func bodyRepoFault(err error) *ScopeFault {
	var fault *ScopeFault
	if errors.As(err, &fault) {
		return fault
	}
	return nil
}

// readGitHubReadRequest reads a read mint's body out of the call the handler
// already read (readCall), which is where the person's own ID token was
// registered with the service's redaction for the length of this call.
//
// The bound is the mint's 4 KiB and not the gateway's: the whole request is two
// short fields, so a body larger than this is not a read mint. The decode is
// strict, as every body of this contract is, which is what makes a request that
// tries to name the permissions, a second repository or an API root a refusal
// rather than a request whose extra field was quietly dropped.
func readGitHubReadRequest(body []byte) (GitHubReadRequest, error) {
	if len(body) > maxMintRequestBytes {
		return GitHubReadRequest{}, fmt.Errorf("the body is larger than the %d bytes this service accepts", maxMintRequestBytes)
	}
	var req GitHubReadRequest
	if err := decodeStrict(body, &req); err != nil {
		return GitHubReadRequest{}, errors.New("the body is not one JSON object of two fields")
	}
	if _, _, ok := gitprov.SplitRepo(req.Repository); !ok {
		return GitHubReadRequest{}, errors.New("the call names no repository (owner/name)")
	}
	// An App ID the call does not name is not a fault any more: the project's
	// own record answers for it (serviceAppID). One it does name is held to the
	// shape here, so a call that named something that is not an App is refused
	// by this service rather than by GitHub.
	if req.AppID != "" && !appIDRE.MatchString(req.AppID) {
		return GitHubReadRequest{}, errors.New("the GitHub App ID the call names is not 1 to 20 digits")
	}
	return req, nil
}

// githubRead answers one read mint call. It is reached from ServeHTTP's branch
// ahead of RequestFromHTTP, and it does there what bitbucketRead does: it
// verifies its caller, reads its call, resolves what the call names, reads the
// credential it mints from, mints, and records the act.
//
// The order below is why each step is where it is, and it is bitbucket.go's
// order step for step:
//
//   - the caller, first, and on its own token: this is the route's whole
//     admission. A refusal here is typed and has no line — nothing is verified
//     yet, so there is no caller for a line to name.
//   - the run identity the class does not take, before anything else is read: a
//     person who presents one is refused as a shape of call this route does not
//     have.
//   - the call's body, whose read is ALSO the registration of the person's own
//     token with the call-scoped scrub.
//   - the operator's stop flag, read BEFORE the bundle, so a stopped service
//     reads no credential at all. It is the global switch alone, with no slug
//     (F34): this route has no run.
//   - the bundle and the App key, failing closed.
//   - the repository, resolved through the installation's inventory.
//   - the App the mint is signed as: the one the call named, else the one the
//     project records for that repository.
//   - the mint, against api.github.com and no other host.
//   - the answer, built, audited and handed over in that order (answerGitHubRead).
func (s *Server) githubRead(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	purpose, credential := routeAct(r.URL.Path)
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		// No line: the call is refused before its caller was verified, which is
		// the one refusal on this route with nothing to name.
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	path := r.URL.Path
	actions := path == PersonActionsTokenPath
	coordinator, orchestrator := false, false
	perms := github.PersonReadTokenPermissions()
	caller, err := s.cfg.Auth.VerifyPersonCaller(ctx, tok)
	if errors.Is(err, ErrUnverifiedJob) {
		// Not a person. The coordinator is the one other caller VerifyReadCaller
		// admits, so an admission there is the coordinator's, and it mints its
		// own narrow set and never the person's (R2).
		c, cerr := s.cfg.Auth.VerifyReadCaller(ctx, tok)
		var noClass readNoClassError
		switch {
		case cerr == nil:
			caller, err, coordinator, perms = c, nil, true, github.CoordinatorTokenPermissions()
		case !errors.As(cerr, &noClass):
			// In a class and failing its checks: say that, not "not a person".
			err = cerr
		default:
			// The orchestrator daemon reads what landing needs, by a set of its own.
			o, oerr := s.cfg.Auth.VerifyOrchestrator(ctx, tok)
			switch {
			case oerr == nil:
				caller, err, orchestrator, perms = o, nil, true, github.OrchestratorReadTokenPermissions()
			case !errors.Is(oerr, ErrUnverifiedJob):
				err = oerr
			}
		}
	}
	if err != nil {
		// The class's own refusal, answered the way the read route answers the
		// person class's: a typed refusal and no line.
		s.refuseVerifier(w, err)
		return
	}
	if actions {
		if coordinator {
			s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusUnverified, ErrorUnverifiedJobIdentity,
				"this route mints for a person or the orchestrator, not the coordinator")
			return
		}
		perms = github.ActionsTokenPermissions()
	}
	if id := r.Header.Get(HeaderRunIdentity); id != "" {
		s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusUnverified, ErrorUnverifiedRunIdentity,
			"this route takes no run identity: it mints for a person or the coordinator, and a caller presenting a run is a call of a shape it does not have")
		return
	}
	if job := r.Header.Get(HeaderRunJob); job != "" {
		s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusUnverified, ErrorUnverifiedRunIdentity,
			"this route takes no run identity: it mints for a person or the coordinator, and a caller naming a job is a call of a shape it does not have")
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		// A body this service will not hold is a refused REQUEST and not an
		// unavailable service. The read is also what registers the caller's own
		// token with the call's scrub, so nothing below this line can echo it.
		s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	req, err := readGitHubReadRequest(cl.body)
	if err != nil {
		// The refusal names the field and never what the call sent, and it is
		// answered before the bundle is read: a request this contract refuses
		// reads no credential at all.
		s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		// An unreadable switch is not an off switch (budget's own rule), so the
		// call is refused rather than served.
		s.refuseGitHubRead(ctx, w, path, caller, "", ClassStopped, StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		s.refuseGitHubRead(ctx, w, path, caller, "", ClassStopped, StatusUnavailable, ErrorStateUnavailable,
			"the credentials service is stopped by the "+which+" kill switch")
		return
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		s.refuseGitHubRead(ctx, w, path, caller, "", ClassBundle, StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	key, err := appKey(b)
	if err != nil {
		// The App key's own two refusals, respelled so that a read mint's
		// operator reads the act it was asked for: the sentences are the mint's
		// own and say the same thing, because it is the same key in the same
		// bundle that is missing or malformed.
		if errors.Is(err, ErrMintNoAppKey) {
			err = ErrGitHubReadNoAppKey
		} else {
			err = ErrGitHubReadBadAppKey
		}
		s.refuseGitHubRead(ctx, w, path, caller, "", ClassAppKey, StatusUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	br, admitted, err := admittedBodyRepo(ctx, s.cfg.Policy, gitprov.KindGitHub, req.Repository)
	if err != nil {
		// A policy that could not be read is the service's own failure and is
		// answered as unavailable, never as a verdict about the call (R3).
		s.refuseGitHubRead(ctx, w, path, caller, "", ClassPolicy, StatusUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	if !admitted {
		// The refusal names the repository, which is the caller's own text and
		// not a credential: an operator reading it has to know which repository
		// was asked about — and only while that text is a repository NAME, so
		// nothing a caller sent that is not one is repeated (readRefusalMessage).
		s.refuseGitHubRead(ctx, w, path, caller, "", "", StatusRequestRefused, ErrorRequestRefused,
			readRefusalMessage(ErrGitHubReadUnknownRepository, req.Repository))
		return
	}
	// The App the mint is signed as: the one the call named, else the one this
	// project records for the repository. The record is read LAST, after the
	// repository is known to be one this installation serves, so a call naming
	// no App ID for a repository the installation does not hold is still
	// refused as the repository it named and never as a missing record.
	appID := s.serviceAppID(req.AppID, br.slug)
	if appID == "" {
		s.refuseGitHubRead(ctx, w, path, caller, br.slug, ClassAppID, StatusUnavailable, ErrorStateUnavailable, ErrGitHubReadNoAppID.Error())
		return
	}
	opts := github.Options{
		Owner: br.owner, Repo: br.name, AppID: appID, PrivateKey: key,
		HTTP: s.cfg.Client, Now: s.now,
	}
	token, expires, err := github.MintInstallationToken(ctx, opts, perms)
	// An installation that has not granted the CI reads keeps the narrow token,
	// so the daemon's triage goes on reading pull requests (D5443).
	if orchestrator && !actions && grantRefused(err) {
		s.log.Warn("credsvc: GitHub refused the CI reads; minting without them", "repository", br.slug)
		token, expires, err = github.MintInstallationToken(ctx, opts, github.CoordinatorTokenPermissions())
	}
	if err != nil {
		// The refusal carries the class and, when GitHub answered, the status
		// it answered with — both as FIELDS of the body and not in its
		// sentence, because a caller prints the fields and drops the sentence
		// (the message is written for this operator's log). GitHub's own text
		// rides in neither: the request that failed carried the App's JWT, so
		// an upstream that echoed the request would be putting a bearer
		// credential in this service's log.
		attrs := []any{"purpose", purpose, "credential", credential, "repository", br.slug}
		var se *httpjson.StatusError
		upstream := 0
		if errors.As(err, &se) {
			upstream = se.Status
			attrs = append(attrs, "status", upstream)
		}
		s.log.Warn("credsvc: the GitHub read token could not be minted", attrs...)
		s.refuseGitHubReadWire(ctx, w, path, caller, br.slug, StatusUnavailable, WireError{
			Error:          ErrorStateUnavailable,
			Class:          ClassUpstream,
			UpstreamStatus: upstream,
			Message:        ErrGitHubReadGitHub.Error(),
		})
		return
	}
	slug := ""
	if orchestrator && !actions {
		// A name that cannot be read costs the caller the name, never the token.
		slugCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if slug, err = github.AppSlug(slugCtx, opts); err != nil {
			s.log.Warn("credsvc: the GitHub App's name could not be read", "repository", br.slug)
		}
	}
	s.answerGitHubRead(ctx, w, path, caller, br.slug, GitHubReadResponse{Token: token, ExpiresAt: expires, Repository: req.Repository, AppSlug: slug})
}

// grantRefused reports a 4xx that asking for less may cure: not a rejected
// JWT and not a rate limit.
func grantRefused(err error) bool {
	var se *httpjson.StatusError
	if !errors.As(err, &se) || se.Status < 400 || se.Status > 499 {
		return false
	}
	switch se.Status {
	case http.StatusUnauthorized, http.StatusTooManyRequests:
		return false
	case http.StatusForbidden:
		return se.RetryAfter == "" && !strings.Contains(strings.ToLower(se.Body), "rate limit")
	}
	return true
}

// serviceAppID is the GitHub App a read mint for one repository is signed as:
// the one the call named, else the one the installation records for it
// (Config.RepoAppIDs, the project's own record of the repository). The empty
// string is a repository this project records no App for, and the route refuses
// it by that name rather than minting under another App's number — a mint signed
// as the wrong App is one GitHub refuses, and one signed as another project's
// App is a token this installation must never hold.
func (s *Server) serviceAppID(named, slug string) string {
	if named != "" {
		return named
	}
	return s.cfg.RepoAppIDs[slug]
}

// answerGitHubRead builds the read mint's answer, audits the issuance and
// writes it. It is answerRead's order and answerRead's reasons: the answer is
// built first so that a body the service cannot build is a refusal with its own
// line and no issuance line at all, and the audit line is written before the
// token is handed over, because an issuance that cannot be audited is not made
// (C1.13, D143) and a GitHub installation token cannot be unminted.
func (s *Server) answerGitHubRead(ctx context.Context, w http.ResponseWriter, path, caller, repository string, ans GitHubReadResponse) {
	body, err := json.Marshal(ans)
	if err != nil {
		s.log.Error("credsvc: the read mint's answer could not be built", "error", err)
		s.refuseGitHubRead(ctx, w, path, caller, repository, ClassAnswer, StatusUnavailable, ErrorStateUnavailable, readAnswerRefusal)
		return
	}
	if err := s.auditGitHubRead(ctx, path, caller, repository, StatusOK); err != nil {
		s.log.Error("credsvc: the read mint's audit line was not written", "error", err)
		s.refuseGitHubRead(ctx, w, path, caller, repository, ClassAudit, StatusUnavailable, ErrorStateUnavailable, ErrGitHubReadUnaudited.Error())
		return
	}
	writeReadAnswer(w, body)
}

// auditGitHubRead writes one GitHub read mint's line: the person or the
// coordinator as its caller,
// the repository the token was for, the App key as its credential, and NEITHER
// a run nor a job — neither caller holds a run identity or is a job of this
// installation.
//
// It does not go through Identity.Audit because there is no Identity: the read
// path is answered ahead of Verify, which is the only thing that builds one. The
// repository is the installation's SLUG for it and not the "owner/name" the
// caller typed, so the line is keyed the way every other line of this log is.
// purpose and credential come from routeAct, the ONE rule.
func (s *Server) auditGitHubRead(ctx context.Context, path, caller, repository, status string) error {
	purpose, credential := routeAct(path)
	return s.audit.Write(ctx, AuditEvent{
		Caller:     caller,
		Repository: repository,
		Credential: credential,
		Purpose:    purpose,
		Status:     status,
	})
}

// refuseGitHubRead answers one read-mint refusal and records it, in the shape
// refuseRead already has: one typed refusal to the caller, one line to the
// operator, and the caller's answer is the same whether or not the line lands
// (D143).
//
// class is which of the causes the type does not name produced it (wire.go's
// constants), and it is empty for the refusals whose type is the whole answer.
//
// It is reached only once the caller IS verified — the refusals above that point
// are answered by refuse alone, with no line.
func (s *Server) refuseGitHubRead(ctx context.Context, w http.ResponseWriter, path, caller, repository, class string, status int, typ, message string) {
	s.refuseGitHubReadWire(ctx, w, path, caller, repository, status, WireError{Error: typ, Class: class, Message: message})
}

// refuseGitHubReadWire is refuseGitHubRead over a refusal body built whole, for
// the one refusal of this route that carries a third field: the status the
// upstream host answered the mint with.
func (s *Server) refuseGitHubReadWire(ctx context.Context, w http.ResponseWriter, path, caller, repository string, status int, e WireError) {
	if err := s.auditGitHubRead(ctx, path, caller, repository, e.Error); err != nil {
		s.log.Error("credsvc: a refused read mint could not be audited", "error", err)
	}
	WriteWireError(w, status, e)
}
