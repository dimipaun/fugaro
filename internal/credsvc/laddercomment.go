package credsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/task"
)

// The ladder-comment route: the orchestrator daemon names a rung and a run, and
// this service writes the sentence, posts it with its own token and hands no
// token out. It is the label route's gate (labelroute.go) with one act: the same
// caller class, corroboration, token and per-repository write rate, which the
// two routes share.

// LadderCommentPath is the path the daemon asks for the comment on.
const LadderCommentPath = "/v1/github/ladder-comments"

const reasonClosed labelReason = "closed"

func readLadderComment(body []byte) (creds.LadderCommentRequest, error) {
	var req creds.LadderCommentRequest
	if len(body) > maxMintRequestBytes {
		return req, fmt.Errorf("the body is larger than the %d bytes this service accepts", maxMintRequestBytes)
	}
	// Strict, as every body of this contract: the caller cannot send text.
	if err := decodeStrict(body, &req); err != nil {
		return req, errors.New("the body is not one JSON object of this route's fields")
	}
	switch {
	case !validRepoName(req.Repository):
		return req, errors.New("the call names no repository (owner/name)")
	case req.AppID != "" && !appIDRE.MatchString(req.AppID):
		return req, errors.New("the call's App ID is not a GitHub App ID (1 to 20 digits)")
	case req.Number < 1:
		return req, errors.New("the call names no pull request number")
	case !task.ValidRunID(req.RunID):
		return req, errors.New("the call carries no run id of the run that opened the pull request")
	case !creds.ValidLadderRung(req.Rung):
		return req, errors.New("the call names no rung of the ladder (R0 to R4)")
	case !task.ValidRunID(req.LadderRun):
		return req, errors.New("the call carries no run id for the comment's marker (ladder_run)")
	}
	return req, nil
}

func validRepoName(repo string) bool {
	_, _, ok := gitprov.SplitRepo(repo)
	return ok
}

// ladderCommentBody is the whole text the route posts.
func ladderCommentBody(rung, ladderRun string) string {
	return "**Fugaro:** the ladder moved this pull request to rung " + rung + ", run " + ladderRun + ".\n\n" +
		gitprov.TransitionMarker(ladderRun, rung)
}

func (s *Server) ladderCommentRoute(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	_, credential := routeAct(LadderCommentPath)
	tok, err := bearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.cfg.Auth.VerifyOrchestrator(ctx, tok)
	if err != nil {
		s.refuseVerifier(w, err)
		return
	}
	slug := ""
	refuse := func(reason labelReason, status int, typ, message string) {
		if err := s.auditLadderComment(ctx, caller, slug, credential, typ, reason); err != nil {
			s.log.Error("credsvc: a refused ladder comment could not be audited", "error", err)
		}
		WriteWireError(w, status, WireError{Error: typ, Message: message, Reason: string(reason)})
	}
	unavailable := func(reason labelReason, message string) {
		refuse(reason, StatusUnavailable, ErrorStateUnavailable, message)
	}
	refused := func(reason labelReason, message string) {
		refuse(reason, StatusRequestRefused, ErrorRequestRefused, message)
	}
	upstream := func(what string, err error) {
		attrs := []any{"purpose", PurposeLadderComment, "repository", slug}
		var se *httpjson.StatusError
		if errors.As(err, &se) {
			attrs = append(attrs, "status", se.Status)
		}
		s.log.Warn("credsvc: "+what, attrs...)
		if aerr := s.auditLadderComment(ctx, caller, slug, credential, ErrorStateUnavailable, reasonUpstream); aerr != nil {
			s.log.Error("credsvc: a refused ladder comment could not be audited", "error", aerr)
		}
		we := upstreamWireError(err, ErrLabelGitHub.Error())
		we.Reason = string(reasonUpstream)
		relayRetryAfter(w, err)
		WriteWireError(w, StatusUnavailable, we)
	}

	if r.Header.Get(HeaderRunIdentity) != "" || r.Header.Get(HeaderRunJob) != "" {
		refuse(reasonRunIdentity, StatusUnverified, ErrorUnverifiedRunIdentity, "this route takes no run identity: it serves the orchestrator daemon")
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		refused(reasonBadRequest, requestRefused+err.Error())
		return
	}
	req, err := readLadderComment(cl.body)
	if err != nil {
		refused(reasonBadRequest, requestRefused+err.Error())
		return
	}
	kind := gitprov.KindBitbucket
	if req.AppID != "" {
		kind = gitprov.KindGitHub
	}
	named, _ := bodyRepoOf(kind, req.Repository)
	slug = named.slug
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		unavailable(reasonStateUnreadable, "the operator's stop switches could not be read")
		return
	}
	if on {
		unavailable(reasonStopped, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	host, err := s.labelHostOf(ctx, s.cfg.Policy, req.Repository, req.AppID)
	if err != nil {
		if fault := bodyRepoFault(err); fault != nil {
			reason := reasonPolicyUnreadable
			if fault.What == unreadProject {
				reason = reasonProjectUnreadable
			}
			unavailable(reason, err.Error())
			return
		}
		refused(reasonUnknownRepository, readRefusalMessage(err, req.Repository))
		return
	}
	slug, credential = host.slug, labelCredential(host.bitbucket)
	if host.bitbucket {
		unavailable(reasonUnsupported, "the ladder comments on GitHub pull requests only")
		return
	}
	if err := host.checkAppID(req.AppID); err != nil {
		refused(reasonAppID, err.Error())
		return
	}
	if !s.labels.allow(host.slug, true) {
		unavailable(reasonRateLimited, labelRateRefusal(true))
		return
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		unavailable(reasonBundleUnreadable, BundleRefusal(err))
		return
	}
	key, err := appKey(b)
	if err != nil {
		if errors.Is(err, ErrMintNoAppKey) {
			unavailable(reasonNoAppKey, ErrLabelNoAppKey.Error())
		} else {
			unavailable(reasonBadAppKey, ErrLabelBadAppKey.Error())
		}
		return
	}
	provider, err := github.New(github.Options{
		Owner: host.owner, Repo: host.name, AppID: req.AppID, PrivateKey: key,
		HTTP: s.cfg.Client, Now: s.now,
	})
	if err != nil {
		unavailable(reasonUpstream, ErrLabelGitHub.Error())
		return
	}
	provider.UseServiceTokens(&labelTokenSource{
		state: s.labels, s: s, slug: host.slug, owner: host.owner, repo: host.name, appID: req.AppID, key: key,
	})
	if err := s.labelCorroborate(ctx, provider, req.Number, req.RunID, host.owner+"/"+host.name); err != nil {
		if errors.Is(err, ErrLabelNotCorroborated) {
			refused(reasonNotCorroborated, err.Error())
			return
		}
		upstream("the ladder comment's pull request could not be read", err)
		return
	}
	info, err := provider.PullRequest(ctx, req.Number)
	if err != nil {
		upstream("the ladder comment's pull request could not be read", err)
		return
	}
	if info.State != gitprov.PROpen {
		refused(reasonClosed, "the pull request is not open")
		return
	}
	comments, err := provider.GeneralComments(ctx, req.Number)
	if err != nil {
		upstream("the pull request's comments could not be read", err)
		return
	}
	marker := gitprov.TransitionMarker(req.LadderRun, req.Rung)
	posted := false
	for _, c := range comments {
		// Only our own: anyone can type a marker.
		posted = posted || c.Self && strings.Contains(c.Body, marker)
	}
	if !posted {
		// shortcut: two calls at once can both post; the daemon is one writer per
		// item, so claim the marker in the database only if that changes.
		if err := provider.Comment(ctx, gitprov.PR{Number: req.Number}, ladderCommentBody(req.Rung, req.LadderRun)); err != nil {
			upstream("the ladder comment was not posted", err)
			return
		}
	}
	if err := s.auditLadderComment(ctx, caller, slug, credential, StatusOK, ""); err != nil {
		s.log.Error("credsvc: the ladder comment's audit line was not written", "error", err)
		refuse(reasonUnaudited, StatusUnavailable, ErrorStateUnavailable, ErrLabelUnaudited.Error())
		return
	}
	writeReadAnswer(w, []byte("{}"))
}

// auditLadderComment writes the route's one line: no comment text, no run.
func (s *Server) auditLadderComment(ctx context.Context, caller, repository, credential, status string, reason labelReason) error {
	return s.audit.Write(ctx, AuditEvent{
		Caller:     caller,
		Repository: repository,
		Credential: credential,
		Purpose:    PurposeLadderComment,
		Status:     status,
		Reason:     string(reason),
	})
}
