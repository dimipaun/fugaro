package credsvc

// The settle mint (G10b, D3910): the COORDINATOR asks this service for the
// settle-only installation token `coordinator settle` writes a change set's
// pull requests with, and the service mints it from the App key its bundle
// holds, so the coordinator holds no App key.
//
// What makes the route what it is:
//
//   - The caller is the coordinator's own account and nobody else: a person
//     is refused by name, and every other class by its own verifier.
//   - The token is bound to the set. The body names each member's repository,
//     pull request and head; the service reads every pull request and refuses a
//     head that moved, a repository the published allow_repos does not admit
//     and members under more than one owner. The token covers exactly those
//     repositories, with github.MintSettleToken's fixed pull_requests: write.
//   - The mint is rate limited per repository in this instance's memory, as
//     MergeMintPath is.
//   - Audit: one line per member repository BEFORE the token is minted, so an
//     unaudited token is never issued, and a second line when the mint then
//     fails.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/task"
)

// SettleMintPath is the path the coordinator asks for a settle token on, served
// ahead of the shared request parse. creds.SettleMintPath is the same path.
const SettleMintPath = "/v1/github/settle-token"

// SettleMintMember is one pull request of the change set: its repository
// ("owner/name"), its number and the head it must still be at.
type SettleMintMember struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	HeadSHA    string `json:"head_sha"`
}

// SettleMintRequest is the settle mint's body. There is no permission field and
// no API root: the set is github.MintSettleToken's and the host is api.github.com.
// AppID is optional, answered from the project's record as a read mint's is.
type SettleMintRequest struct {
	ChangeSet string             `json:"change_set"`
	Members   []SettleMintMember `json:"members"`
	AppID     string             `json:"app_id,omitempty"`
}

// SettleMintResponse is the answer: the token, its expiry and the repositories
// it covers, in the spelling the call used.
type SettleMintResponse struct {
	Token        string    `json:"token"`
	ExpiresAt    time.Time `json:"expires_at"`
	Repositories []string  `json:"repositories"`
}

var (
	ErrSettleMintNotCoordinator = errors.New("credsvc: only the coordinator may ask for a settle token")
	ErrSettleMintOwners         = errors.New("credsvc: the change set's repositories are under more than one owner")
	ErrSettleMintHeadMoved      = errors.New("credsvc: a pull request's head is not the commit the call named")
	ErrSettleMintRateLimited    = errors.New("credsvc: this repository has been minted for as often as this service allows")
	ErrSettleMintGitHub         = errors.New("credsvc: GitHub did not answer the settle mint")
	ErrSettleMintUnaudited      = errors.New("credsvc: the settle mint could not be audited, so no installation token was issued")
)

// settleReadPermissions is the reach of the token the head check reads pull
// requests with. It never leaves this process.
func settleReadPermissions() map[string]string {
	return map[string]string{"pull_requests": "read", "metadata": "read"}
}

func readSettleMintRequest(body []byte) (SettleMintRequest, error) {
	if len(body) > maxMintRequestBytes {
		return SettleMintRequest{}, fmt.Errorf("the body is larger than the %d bytes this service accepts", maxMintRequestBytes)
	}
	var req SettleMintRequest
	if err := decodeStrict(body, &req); err != nil {
		return SettleMintRequest{}, errors.New("the body is not one JSON object of its three fields")
	}
	if !task.ValidRunID(req.ChangeSet) {
		return SettleMintRequest{}, errors.New("the call names no change set")
	}
	if n := len(req.Members); n < 1 || n > task.MaxChangeSetMembers {
		return SettleMintRequest{}, fmt.Errorf("the call names %d members, and a change set has 1 to %d", n, task.MaxChangeSetMembers)
	}
	for _, m := range req.Members {
		if _, _, ok := gitprov.SplitRepo(m.Repository); !ok {
			return SettleMintRequest{}, errors.New("a member names no repository (owner/name)")
		}
		if m.Number < 1 {
			return SettleMintRequest{}, errors.New("a member names no pull request number")
		}
		if !headRE.MatchString(m.HeadSHA) {
			return SettleMintRequest{}, errors.New("a member names no head commit (40 hex digits)")
		}
	}
	if req.AppID != "" && !appIDRE.MatchString(req.AppID) {
		return SettleMintRequest{}, errors.New("the GitHub App ID the call names is not 1 to 20 digits")
	}
	return req, nil
}

// settleMint answers one settle mint call. Its order is mergeMint's: caller,
// run identity, body, stop switch, repositories, rate, bundle, then the head
// check, then the audit lines, and only then the mint.
func (s *Server) settleMint(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	purpose, credential := routeAct(r.URL.Path)
	tok, err := bearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	// A person passes VerifyReadCaller too; the person list is asked first so
	// that only the coordinator is left.
	_, perr := s.cfg.Auth.VerifyPersonCaller(ctx, tok)
	caller, err := s.cfg.Auth.VerifyReadCaller(ctx, tok)
	if err != nil {
		s.refuseVerifier(w, err)
		return
	}
	if perr == nil || errors.Is(perr, ErrUnavailable) {
		s.refuseSettleMint(ctx, w, caller, "", StatusUnverified, ErrorUnverifiedJobIdentity, ErrSettleMintNotCoordinator.Error())
		return
	}
	if r.Header.Get(HeaderRunIdentity) != "" || r.Header.Get(HeaderRunJob) != "" {
		s.refuseSettleMint(ctx, w, caller, "", StatusUnverified, ErrorUnverifiedRunIdentity,
			"this route takes no run identity: it mints for the coordinator, and a caller presenting a run is a call of a shape it does not have")
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		s.refuseSettleMint(ctx, w, caller, "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	req, err := readSettleMintRequest(cl.body)
	if err != nil {
		s.refuseSettleMint(ctx, w, caller, "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		s.refuseSettleMint(ctx, w, caller, "", StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		s.refuseSettleMint(ctx, w, caller, "", StatusUnavailable, ErrorStateUnavailable,
			"the credentials service is stopped by the "+which+" kill switch")
		return
	}
	repos := make([]bodyRepo, len(req.Members))
	names := make([]string, len(req.Members))
	seen := map[string]bool{}
	for i, m := range req.Members {
		br, admitted, err := admittedBodyRepo(ctx, s.cfg.Policy, gitprov.KindGitHub, m.Repository)
		switch {
		case err != nil:
			s.refuseSettleMint(ctx, w, caller, "", StatusUnavailable, ErrorStateUnavailable, err.Error())
			return
		case !admitted:
			s.refuseSettleMint(ctx, w, caller, "", StatusRequestRefused, ErrorRequestRefused,
				readRefusalMessage(ErrGitHubReadUnknownRepository, m.Repository))
			return
		case seen[br.canonical]:
			s.refuseSettleMint(ctx, w, caller, repos[0].slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"a repository is named twice")
			return
		case i > 0 && br.owner != repos[0].owner:
			s.refuseSettleMint(ctx, w, caller, repos[0].slug, StatusRequestRefused, ErrorRequestRefused, ErrSettleMintOwners.Error())
			return
		}
		seen[br.canonical] = true
		repos[i], names[i] = br, br.name
	}
	first, owner := repos[0].slug, repos[0].owner
	for _, br := range repos {
		if !s.settleMints.allow(br.slug) {
			s.refuseSettleMint(ctx, w, caller, br.slug, StatusUnavailable, ErrorStateUnavailable,
				ErrSettleMintRateLimited.Error()+": this service mints for one repository "+fmt.Sprint(mergeMintPerRepo)+" times an hour, and this repository has been minted for as often as that")
			return
		}
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		s.refuseSettleMint(ctx, w, caller, first, StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	key, err := appKey(b)
	if err != nil {
		if errors.Is(err, ErrMintNoAppKey) {
			err = ErrGitHubReadNoAppKey
		} else {
			err = ErrGitHubReadBadAppKey
		}
		s.refuseSettleMint(ctx, w, caller, first, StatusUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	appID := s.serviceAppID(req.AppID, repos[0].slug)
	if appID == "" {
		s.refuseSettleMint(ctx, w, caller, first, StatusUnavailable, ErrorStateUnavailable, ErrGitHubReadNoAppID.Error())
		return
	}
	opts := github.Options{Owner: owner, AppID: appID, PrivateKey: key, HTTP: s.cfg.Client, Now: s.now}

	// The binding: every pull request is still at the head the call named. The
	// read token never leaves this process.
	readToken, _, err := github.MintRepositoriesToken(ctx, opts, names, settleReadPermissions())
	if err != nil {
		s.settleUpstreamRefusal(ctx, w, caller, first, purpose, credential, err)
		return
	}
	for i, m := range req.Members {
		var pr struct {
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		path := "/repos/" + repos[i].owner + "/" + repos[i].name + "/pulls/" + strconv.Itoa(m.Number)
		if err := s.githubGet(ctx, readToken, path, &pr); err != nil || pr.Head.SHA != m.HeadSHA {
			// An unreadable pull request is not one at the named head: refuse.
			s.log.Warn("credsvc: the settle mint's head check refused", "purpose", purpose, "credential", credential, "repository", repos[i].slug)
			s.refuseSettleMint(ctx, w, caller, repos[i].slug, StatusRequestRefused, ErrorRequestRefused, ErrSettleMintHeadMoved.Error())
			return
		}
	}

	// The audit lines come before the mint: a token that cannot be audited is
	// never issued, and one GitHub granted cannot be unminted.
	for _, br := range repos {
		if err := s.auditSettleMint(ctx, caller, br.slug, StatusOK); err != nil {
			s.log.Error("credsvc: the settle mint's audit line was not written", "error", err)
			s.refuseSettleMint(ctx, w, caller, br.slug, StatusUnavailable, ErrorStateUnavailable, ErrSettleMintUnaudited.Error())
			return
		}
	}
	token, expires, err := github.MintSettleToken(ctx, opts, names)
	if err != nil {
		s.settleUpstreamRefusal(ctx, w, caller, first, purpose, credential, err)
		return
	}
	out := make([]string, len(req.Members))
	for i, m := range req.Members {
		out[i] = m.Repository
	}
	body, err := json.Marshal(SettleMintResponse{Token: token, ExpiresAt: expires, Repositories: out})
	if err != nil {
		s.log.Error("credsvc: the settle mint's answer could not be built", "error", err)
		s.refuseSettleMint(ctx, w, caller, first, StatusUnavailable, ErrorStateUnavailable, readAnswerRefusal)
		return
	}
	writeReadAnswer(w, body)
}

// settleUpstreamRefusal answers a failed GitHub call with the service's own
// sentence and the class of the failure; GitHub's text never reaches a caller
// or a log, because the failed request carried the App's JWT.
func (s *Server) settleUpstreamRefusal(ctx context.Context, w http.ResponseWriter, caller, repo, purpose, credential string, err error) {
	attrs := []any{"purpose", purpose, "credential", credential, "repository", repo}
	var se *httpjson.StatusError
	if errors.As(err, &se) {
		attrs = append(attrs, "status", se.Status)
	}
	s.log.Warn("credsvc: the settle token could not be minted", attrs...)
	s.refuseSettleMint(ctx, w, caller, repo, StatusUnavailable, ErrorStateUnavailable, ErrSettleMintGitHub.Error())
}

func (s *Server) auditSettleMint(ctx context.Context, caller, repository, status string) error {
	purpose, credential := routeAct(SettleMintPath)
	return s.audit.Write(ctx, AuditEvent{
		Caller:     caller,
		Repository: repository,
		Credential: credential,
		Purpose:    purpose,
		Status:     status,
	})
}

// refuseSettleMint answers one refusal of a verified caller with one line.
func (s *Server) refuseSettleMint(ctx context.Context, w http.ResponseWriter, caller, repository string, status int, typ, message string) {
	if err := s.auditSettleMint(ctx, caller, repository, typ); err != nil {
		s.log.Error("credsvc: a refused settle mint could not be audited", "error", err)
	}
	s.refuse(w, status, typ, message)
}
