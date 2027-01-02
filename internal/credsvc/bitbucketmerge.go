package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The Bitbucket merge (D4981): the orchestrator daemon names one pull request
// and what it must still be, and the service re-reads it and merges it. It is
// the merge mint's counterpart with no token handed out, because a Bitbucket
// token is not bound to a pull request or a head either.

// BitbucketMergePath is the path the daemon asks for the merge on.
const BitbucketMergePath = creds.BitbucketMergePath

// BitbucketDraftPath is the path the daemon asks on to mark a pull request
// ready, or to make it a draft again when its landing is called off.
const BitbucketDraftPath = creds.BitbucketDraftPath

// readBitbucketMerge reads either route's body: only the draft route's has a
// state, and it must have one.
func readBitbucketMerge(body []byte, draft bool) (creds.BitbucketDraftRequest, error) {
	var req creds.BitbucketDraftRequest
	if len(body) > maxMintRequestBytes {
		return req, fmt.Errorf("the body is larger than the %d bytes this service accepts", maxMintRequestBytes)
	}
	// Strict, as every body of this contract: a field nobody reads is refused,
	// because this is a security allow-list.
	into := any(&req.BitbucketMergeRequest)
	if draft {
		into = &req
	}
	if err := decodeStrict(body, into); err != nil {
		return req, errors.New("the body is not one JSON object of this route's fields")
	}
	switch {
	case !validRepoName(req.Repository):
		return req, errors.New("the call names no repository (owner/name)")
	case req.Number < 1:
		return req, errors.New("the call names no pull request number")
	case !headRE.MatchString(req.HeadSHA):
		return req, errors.New("the call names no head commit (40 hex digits)")
	case !config.ValidBranchName(req.Base):
		return req, errors.New("the call names no base branch")
	case !config.ValidBranchName(req.Branch):
		return req, errors.New("the call names no source branch")
	case draft && req.State != creds.BitbucketStateReady && req.State != creds.BitbucketStateDraft:
		return req, errors.New("the call's state is neither ready nor draft")
	}
	return req, nil
}

// bitbucketMerge answers one merge, or one change of a draft. Its order is the merge mint's, and the audit
// line is written between the last check and the merge: a merge cannot be undone,
// so one this service cannot record is not made (D143). What Bitbucket then
// answers goes to the log and the caller, not to a second line. Both routes count
// against one hourly limit.
func (s *Server) bitbucketMerge(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	purpose, credential := routeAct(r.URL.Path)
	drafting := r.URL.Path == BitbucketDraftPath
	nothing := "nothing was merged: "
	if drafting {
		nothing = "the draft was not changed: "
	}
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
	slug, recorded := "", false
	record := func(status, reason string) error {
		err := s.audit.Write(ctx, AuditEvent{Caller: caller, Repository: slug, Credential: credential,
			Purpose: purpose, Status: status, Reason: reason})
		recorded = err == nil
		return err
	}
	refuse := func(status int, we WireError) {
		if !recorded {
			if err := record(we.Error, we.Reason); err != nil {
				s.log.Error("credsvc: a refused Bitbucket call could not be audited", "error", err)
			}
		}
		WriteWireError(w, status, we)
	}
	unavailable := func(reason labelReason, message string) {
		refuse(StatusUnavailable, WireError{Error: ErrorStateUnavailable, Message: message, Reason: string(reason)})
	}
	refused := func(reason labelReason, message string) {
		refuse(StatusRequestRefused, WireError{Error: ErrorRequestRefused, Message: message, Reason: string(reason)})
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		if r.Header.Get(h) != "" {
			refuse(StatusUnverified, WireError{Error: ErrorUnverifiedRunIdentity, Reason: string(reasonRunIdentity),
				Message: "this route takes no run or build identity: it acts for the orchestrator daemon"})
			return
		}
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		refused(reasonBadRequest, requestRefused+err.Error())
		return
	}
	req, err := readBitbucketMerge(cl.body, drafting)
	if err != nil {
		refused(reasonBadRequest, requestRefused+err.Error())
		return
	}
	br, ok := bodyRepoOf(gitprov.KindBitbucket, req.Repository)
	if !ok {
		refused(reasonBadRequest, requestRefused+"the call names no Bitbucket repository (owner/name)")
		return
	}
	slug = br.slug
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		unavailable(reasonStateUnreadable, "the operator's stop switches could not be read")
		return
	}
	if on {
		unavailable(reasonStopped, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	sc := scopeOfCall(ctx, s)
	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		unavailable(reasonPolicyUnreadable, "the project's published policy could not be read")
		return
	}
	admitted, err := s.admits(ctx, shared, shared.AllowRepos, br.canonical)
	if err != nil {
		unavailable(reasonProjectUnreadable, unreadProject)
		return
	}
	if !admitted {
		refused(reasonUnknownRepository, requestRefused+"the repository is not in the project's inventory")
		return
	}
	if !s.mergeMints.allow(slug) {
		unavailable(reasonRateLimited, fmt.Sprintf("this service merges and changes drafts for one repository %d times an hour, and this one has asked as often as that", mergeMintPerRepo))
		return
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		unavailable(reasonBundleUnreadable, BundleRefusal(err))
		return
	}
	name, token, err := s.chooseBitbucketToken(ctx, sc.Forge().Bitbucket(),
		bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}, br.canonical, true)
	if err != nil {
		var refusal *bbtokens.Refusal
		if errors.As(err, &refusal) {
			unavailable(reasonNoToken, refusal.Error())
			return
		}
		unavailable(reasonStateUnreadable, "the Bitbucket token could not be chosen")
		return
	}
	credential = string(name)
	var entries []projectpolicy.BitbucketTokenNode
	if shared.BitbucketTokens != nil {
		entries = shared.BitbucketTokens.Entries
	}
	own, _ := projectpolicy.BitbucketOwnIdentities(entries, shared.BitbucketToken)
	prov, err := bitbucket.New(bitbucket.Options{Workspace: br.owner, Slug: br.name, Token: token, HTTP: s.cfg.Client, OwnIdentities: own})
	if err != nil {
		unavailable(reasonInternal, "the Bitbucket provider could not be built")
		return
	}
	want := bitbucket.MergeWant{Number: req.Number, Head: req.HeadSHA, Base: req.Base, Branch: req.Branch,
		Record: func() error { return record(StatusOK, "") }}
	outcome := gitprov.MergeOutcome(req.State)
	if drafting {
		err = prov.DraftRechecked(ctx, want, req.State == creds.BitbucketStateDraft)
	} else {
		outcome, err = prov.MergeRechecked(ctx, want)
	}
	attrs := []any{"purpose", purpose, "repository", slug, "credential", credential, "number", req.Number}
	if err != nil {
		reason := string(reasonInternal)
		var mr *bitbucket.MergeRefusal
		if errors.As(err, &mr) {
			reason = mr.Reason
		}
		// The host's status, and never its words: the call carried a credential.
		var se *httpjson.StatusError
		if errors.As(err, &se) {
			attrs = append(attrs, "status", se.Status)
		}
		s.log.Warn("credsvc: a Bitbucket write was not made", append(attrs, "reason", reason)...)
		we := upstreamWireError(err, nothing+reason)
		we.Reason = reason
		switch reason {
		case bitbucket.MergeUnread, bitbucket.MergeUnrecorded, bitbucket.MergeHostRefused, bitbucket.MergeDraftRefused, bitbucket.MergeRateLimited, string(reasonInternal):
			refuse(StatusUnavailable, we)
		case bitbucket.MergeNotPermitted:
			we.Error = ErrorMergeRefused
			refuse(StatusUnavailable, we)
		default:
			refused(labelReason(reason), we.Message)
		}
		return
	}
	s.log.Info("credsvc: a Bitbucket write was asked for", append(attrs, "outcome", string(outcome))...)
	if !recorded {
		if err := record(StatusOK, string(outcome)); err != nil {
			unavailable(reasonUnaudited, "the call could not be audited; it changed nothing")
			return
		}
	}
	body, err := json.Marshal(creds.BitbucketMergeAnswer{Repository: req.Repository, Number: req.Number, Outcome: outcome})
	if err != nil {
		// No typed refusal: a caller reads one as nothing merged.
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeReadAnswer(w, body)
}
