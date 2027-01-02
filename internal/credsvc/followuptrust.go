package credsvc

// The follow-up trust route (docs/followup-trust, R3, R4, R14): a run asks which
// commenters hold a role on its own repository. The answer and the audit line
// name no role, address or person, because a run's own agent can ask.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// FollowUpTrustPath is the run route; creds.FollowUpTrustPath is the client's spelling.
const FollowUpTrustPath = creds.FollowUpTrustPath

const (
	followUpTrustCallers = "this route answers a run about its own repository, and the call carries no run identity"
	followUpTrustReview  = "this route answers a run that has a branch, and a review run has none"
)

// maxFollowUpTrustBytes is well above MaxFollowUpTrustIDs of the longest IDs.
const maxFollowUpTrustBytes = 64 << 10

// FollowUpTrustRecords is the roster and the map of people's git accounts.
// RTDBAccess is the real reader.
type FollowUpTrustRecords interface {
	AccessRecords
	Accounts(ctx context.Context) (accesslib.Accounts, error)
}

// Accounts reads the map of people's git accounts; a nil DB holds none.
func (a RTDBAccess) Accounts(ctx context.Context) (accesslib.Accounts, error) {
	if a.DB == nil {
		return accesslib.Accounts{}, nil
	}
	return accesslib.ReadAccounts(ctx, a.DB)
}

// trustProjects reads "the installation holds no Bitbucket token" as a project
// that covers nothing, so a person's other grants still count.
type trustProjects struct{ projectpolicy.ProjectResolver }

func (t trustProjects) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	p, err := t.ProjectResolver.RepoProject(ctx, canonical)
	var refusal *bbtokens.Refusal
	if errors.As(err, &refusal) && refusal.Class == bbtokens.ClassNoToken {
		return projectpolicy.RepoProject{}, nil
	}
	return p, err
}

// followUpTrust answers which of the asked IDs count on the run's own repository.
func (s *Server) followUpTrust(ctx context.Context, w http.ResponseWriter, r *http.Request, id Identity, canonical string) {
	if id.Branch == "" || id.Purpose == token.PurposeReview {
		s.refuseCall(ctx, w, id, PurposeFollowUpTrust, "", "", StatusUnverified, ErrorUnverifiedRunIdentity, followUpTrustReview)
		return
	}
	ids, err := readFollowUpTrust(r)
	if err != nil {
		s.refuseCall(ctx, w, id, PurposeFollowUpTrust, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	ans, what, err := s.whoCounts(ctx, canonical, ids)
	if err != nil {
		s.refuseCallCause(ctx, w, id, PurposeFollowUpTrust, "", "", StatusUnavailable, ErrorStateUnavailable, what, err)
		return
	}
	body, err := json.Marshal(ans)
	if err != nil {
		s.refuseCall(ctx, w, id, PurposeFollowUpTrust, "", "", StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	// One line per answer, written before it leaves (D143).
	if err := s.auditCall(ctx, id, PurposeFollowUpTrust, "", "", StatusOK); err != nil {
		s.log.Error("credsvc: a run's trust answer could not be audited", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the call could not be audited, so it was not answered")
		return
	}
	writeReadAnswer(w, body)
}

// readFollowUpTrust reads the asked IDs. Its errors never repeat one.
func readFollowUpTrust(r *http.Request) ([]string, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxFollowUpTrustBytes+1))
	if err != nil {
		return nil, errors.New("the body could not be read")
	}
	if len(body) > maxFollowUpTrustBytes {
		return nil, errors.New("the body is larger than this route accepts")
	}
	var req creds.FollowUpTrustRequest
	// Lenient, unlike the routes beside it: the runner that writes this is
	// deployed apart from the service and may be newer.
	if json.Unmarshal(body, &req) != nil {
		return nil, errors.New("the body is not one JSON object of this route's fields")
	}
	switch {
	case len(req.IDs) == 0:
		return nil, errors.New("the call names no account ID")
	case len(req.IDs) > creds.MaxFollowUpTrustIDs:
		return nil, errors.New("more than " + strconv.Itoa(creds.MaxFollowUpTrustIDs) + " account IDs; ask in batches")
	case slices.Contains(req.IDs, ""):
		return nil, errors.New("an account ID is empty")
	}
	return req.IDs, nil
}

// whoCounts judges ids on canonical. An error is a read that failed, and never
// "nobody"; what is the sentence its refusal carries.
func (s *Server) whoCounts(ctx context.Context, canonical string, ids []string) (ans creds.FollowUpTrustAnswer, what string, err error) {
	none := creds.FollowUpTrustAnswer{Trusted: []string{}, Linked: []string{}}
	ans = none
	records := s.cfg.FollowUpTrust
	if records == nil {
		return none, "this service reads no roles", errors.New("credsvc: Config.FollowUpTrust is unset")
	}
	shared, found, err := scopeOfCall(ctx, s).Policy().Shared(ctx)
	if err != nil {
		return none, "the project's published policy could not be read", labelRead(readPolicyShared, err)
	}
	if !found {
		return none, "", nil
	}
	projects := &askedOnce{ProjectResolver: trustProjects{serviceProjects{s, shared}}}
	admitted, err := projectpolicy.AdmitRepoIn(ctx, projects, shared.AllowRepos, shared.BitbucketProjectPins, canonical)
	if err != nil {
		return none, unreadProject, err
	}
	if !admitted {
		return none, "", nil
	}
	const unreadRoster = "the project's roster could not be read"
	node, err := records.Read(ctx)
	if err != nil {
		return none, unreadRoster, labelRead(readRoster, err)
	}
	if !node.Found {
		// A roster whose last grant was revoked is a roster of nobody, where an
		// account is still linked.
		migrated, err := records.Migrated(ctx)
		if err != nil {
			return none, unreadRoster, labelRead(readRoster, err)
		}
		if !migrated {
			return none, "", nil
		}
	}
	accounts, err := records.Accounts(ctx)
	if err != nil {
		return none, "the project's git accounts could not be read", labelRead(readGitAccounts, err)
	}
	// Implicit stays empty: the budget admins are the last deploy's, so one who
	// was offboarded since would still count (R4).
	in := accesslib.Input{Grants: node.Grants, AllowRepos: shared.AllowRepos, ProjectPins: shared.BitbucketProjectPins}
	provider, _, _ := strings.Cut(canonical, "/")
	for _, id := range ids {
		user, ok := accounts.Holder(provider, id)
		if !ok {
			continue
		}
		ans.Linked = append(ans.Linked, id)
		member, err := accesslib.FindMember(in, user)
		if errors.Is(err, accesslib.ErrAmbiguousMember) {
			continue
		}
		if err != nil {
			return none, unreadRoster, err
		}
		role, err := accesslib.EffectiveIn(ctx, projects, in, member, canonical)
		if err != nil {
			return none, unreadProject, err
		}
		if role.AtLeast(accesslib.RoleOperator) {
			ans.Trusted = append(ans.Trusted, id)
		}
	}
	return ans, "", nil
}
