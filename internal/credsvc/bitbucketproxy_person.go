package credsvc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/task"
)

// HeaderPersonProxy marks a call of the Bitbucket proxy as a person's or the
// coordinator's read (D3903, R5). Like HeaderBuild it is the caller's own word
// and buys nothing by itself: the marked call is admitted by its ID token alone
// (VerifyReadCaller) and decided read-only against one repository of the
// published inventory.
const HeaderPersonProxy = "X-Fugaro-Person-Proxy"

// refusalPersonIdentity is a call that presented a run or a build identity:
// this half takes neither.
const refusalPersonIdentity = "run_identity"

const refusalClassUnread = "caller_unread"

// personProxy serves one read of a person or the coordinator through the
// Bitbucket proxy (G1, R5): the REST reads the rules name for that class, and
// an operator's git fetch, nothing else, bound to one repository of the inventory, with the bundle's own
// token chosen as for a run. It is answered ahead of the shared parse because
// its caller holds no run identity; every refusal after the caller is verified
// writes one line (PurposeBitbucketRead or PurposeBitbucketFetch, the caller and, once classified, the
// repository), and the run-identity and build headers are refused by name.
func (s *Server) personProxy(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.cfg.Auth.VerifyReadCaller(ctx, tok)
	orchestrator := false
	var noClass readNoClassError
	if errors.As(err, &noClass) {
		// The orchestrator daemon makes the landing reads and nothing else.
		if o, oerr := s.cfg.Auth.VerifyOrchestrator(ctx, tok); oerr == nil {
			caller, err, orchestrator = o, nil, true
		} else if !errors.Is(oerr, ErrUnverifiedJob) {
			err = oerr
		}
	}
	if err != nil {
		s.refuseVerifier(w, err)
		return
	}
	id := Identity{JobAccount: caller}
	purpose, credential := PurposeBitbucketRead, config.BitbucketSecret
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild} {
		if r.Header.Get(h) != "" {
			s.logProxyRefusal(id, purpose, refusalPersonIdentity, nil)
			s.refuseCall(ctx, w, id, purpose, credential, "", StatusUnverified, ErrorUnverifiedRunIdentity,
				"this route takes no run or build identity: it serves a person's reads, and a call presenting one is a call of a shape it does not have")
			return
		}
	}
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		s.logProxyRefusal(id, purpose, refusalBuildStopped, err)
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the operator's stop switches could not be read")
		return
	}
	if on {
		s.logProxyRefusal(id, purpose, refusalBuildStopped, nil)
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	req, err := classifyProxy(r)
	if err != nil {
		reason := gitproxy.ReasonCallNotAllowed
		var refusal *gitproxy.Refusal
		if errors.As(err, &refusal) {
			reason = refusal.Reason
		}
		s.refuseProxy(ctx, w, id, purpose, credential, reason)
		return
	}
	if req.Kind == gitproxy.KindFetch {
		purpose = PurposeBitbucketFetch
	}
	if orchestrator && !gitproxy.OrchestratorMay(req) {
		s.refuseProxy(ctx, w, id, purpose, credential, gitproxy.ReasonCallNotAllowed)
		return
	}
	canonical := req.Repo
	if name, ok := strings.CutPrefix(canonical, "bitbucket/"); ok {
		if slug, err := task.Slug(gitprov.KindBitbucket, name); err == nil {
			id.Slug = slug
		}
	}
	lfsBody, ok := s.readProxyBatch(ctx, w, r, id, purpose, credential, &req)
	if !ok {
		return
	}
	sc := scopeOfCall(ctx, s)
	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the project's policy could not be read")
		return
	}
	// The inventory: the published node's allow_repos is every Bitbucket
	// repository of the project (R7), so a repository outside it is refused
	// before any token is read.
	admitted := false
	if canonical != "" {
		if admitted, err = s.admits(ctx, shared, shared.AllowRepos, canonical); err != nil {
			s.refuseUnavailable(ctx, w, id, purpose, credential, unreadProject)
			return
		}
	}
	if !admitted {
		s.refuseProxyRepository(ctx, w, id, purpose, credential, gitproxy.ReasonNotAdmitted, req.Repo, canonical)
		return
	}
	person := gitproxy.Identity{ReadOnly: true, Person: true, Orchestrator: orchestrator}
	// A git fetch hands over the source, so it is the operators' alone, never the
	// coordinator's: they build a catalog image's ARM half from it (#7129).
	if req.Kind == gitproxy.KindFetch {
		_, err := s.cfg.Auth.VerifyPersonCaller(ctx, tok)
		if err != nil && !errors.Is(err, ErrUnverifiedJob) {
			s.logProxyRefusal(id, purpose, refusalClassUnread, err)
			s.refuseUnavailable(ctx, w, id, purpose, credential, "the caller could not be checked")
			return
		}
		person.Clone = err == nil
	}
	verdict, err := gitproxy.DecideIn(ctx, serviceProjects{s, shared}, shared.BitbucketProjectPins, req, person, canonical, shared.BitbucketToken)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, unreadProject)
		return
	}
	if !verdict.Allow {
		s.refuseProxyRepository(ctx, w, id, purpose, credential, verdict.Reason, req.Repo, canonical)
		return
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		s.refuseUnavailable(ctx, w, id, purpose, credential, BundleRefusal(err))
		return
	}
	snap := bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}
	name, token, err := s.chooseBitbucketToken(ctx, sc.Forge().Bitbucket(), snap, canonical, false)
	if err != nil {
		var refusal *bbtokens.Refusal
		if errors.As(err, &refusal) {
			if refusal.Class == bbtokens.ClassThrottled {
				s.logProxyRefusal(id, purpose, string(refusal.Class), refusal)
				s.refuseThrottled(ctx, w, id, purpose, credential, snap, refusal)
				return
			}
			s.refuseProxyReason(ctx, w, id, purpose, credential, string(refusal.Class), refusal)
			return
		}
		s.refuseUnavailable(ctx, w, id, purpose, credential, "the Bitbucket token could not be chosen")
		return
	}
	// A REST read sends nothing; a fetch's POST carries what git wants.
	var body io.Reader
	length := int64(-1)
	switch {
	case req.LFS == gitproxy.LFSBatch:
		body, length = bytes.NewReader(lfsBody), int64(len(lfsBody))
	case req.Kind == gitproxy.KindFetch && r.ContentLength != 0:
		body, length = r.Body, r.ContentLength
	}
	s.forwardBitbucket(ctx, w, r, req, id, purpose, snap, name, token, canonical, body, length)
}
