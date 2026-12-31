package credsvc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// mobileSelfCode answers POST /mobile/v1/self-code: a code for the caller's own
// phone (docs/mobile-identity-pairing/pairing-rules.md, R10). The address comes
// from the caller's Google sign-in and nothing in the request names one.
//
// A caller whose sign-in did not verify leaves no audit line, and every one that
// did leaves exactly one.
//
// shortcut: nothing limits how often one member asks. Each call replaces their own
// self slot, so nothing accumulates, and the service's instance cap bounds the
// cost; add a per-address limit if a member is ever seen to abuse it.
func (s *Server) mobileSelfCode(ctx context.Context, w http.ResponseWriter, r *http.Request, deps MobilePairDeps) {
	raw, err := readMobileBody(r)
	if err == nil {
		err = identitywire.DecodeStrict(raw, &mobilesession.SelfCodeRequest{})
	}
	if err != nil {
		writeMobileError(w, StatusRequestRefused, mobileUnreadableBody(err))
		return
	}
	caller, err := mobileGoogleCaller(ctx, deps.GoogleKeys, r, s.now())
	switch {
	case errors.Is(err, ErrUnverifiedJob):
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity,
			"this route takes a person's own Google ID token, and this call carries none it could verify")
		return
	case err != nil:
		s.log.Error("credsvc: a self-service code's caller could not be verified", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "this service could not read Google's signing keys: try again")
		return
	}

	refuse := func(code mobilesession.Code, message string) {
		s.mobileRefuse(ctx, w, caller, PurposeMobileSelfCode, ReasonNotAdmitted, code, nil, message)
	}
	// 503 and not the pairing's 403: `fugaro pair` tells a member to try again on
	// one and to ask an admin on the other.
	fault := func(cause error) {
		s.log.Error("credsvc: a self-service code could not be issued", "error", cause)
		if err := s.mobileAudit(ctx, caller, PurposeMobileSelfCode, ErrorStateUnavailable); err != nil {
			s.log.Error("credsvc: a refused mobile call could not be audited", "error", err)
		}
		writeMobileError(w, StatusUnavailable, mobileServiceFailure("this project could not issue a code: the operator's log names the failure"))
	}

	if strings.HasSuffix(caller, ".gserviceaccount.com") {
		refuse(mobilesession.CodeNotAMember, "a service account has no phone to pair")
		return
	}
	on, err := deps.Switch.On(ctx)
	if err != nil {
		fault(err)
		return
	}
	if !on {
		refuse(mobilesession.CodeMobileDisabled, mobileOffSentence)
		return
	}
	policy, published, err := deps.Policy.Shared(ctx)
	if err != nil {
		fault(err)
		return
	}
	if !published {
		fault(errMobileUnpublished)
		return
	}
	email, role, err := mobileRosterMember(ctx, deps.Records, deps.ImplicitAdmins, caller)
	if err != nil {
		fault(err)
		return
	}
	if role == accesslib.RoleNone {
		refuse(mobilesession.CodeNotAMember, mobilePolicySentence(mobilesession.CodeNotAMember))
		return
	}
	if policy.MobileStrictNewDevice() {
		refuse(mobilesession.CodeStrictNeedsAdmin, mobileInviteSentence(mobilesession.CodeStrictNeedsAdmin))
		return
	}

	answer, err := s.mobileIssueSelfCode(ctx, deps, email)
	if err != nil {
		fault(err)
		return
	}
	if err := s.mobileAudit(ctx, caller, PurposeMobileSelfCode, StatusOK); err != nil {
		// The code on record is a hash of a nonce nobody was given, so it needs no undo.
		s.log.Error("credsvc: a self-service code's audit line was not written", "error", err)
		writeMobileError(w, StatusUnavailable, mobileServiceFailure("this code could not be recorded, so it is not answered"))
		return
	}
	writeSlipAnswer(w, answer)
}

// mobileIssueSelfCode replaces the member's own slot with a new code and returns
// the answer that carries it.
func (s *Server) mobileIssueSelfCode(ctx context.Context, deps MobilePairDeps, email string) ([]byte, error) {
	endpoint, _, ok := mobileOwnEndpoint(deps.Project.Endpoint)
	if !ok {
		return nil, errors.New("this service does not know its own mobile endpoint")
	}
	published, err := deps.Nodes.ConsumerKey(ctx)
	if err != nil {
		return nil, err
	}
	consumerKey, err := base64.RawURLEncoding.DecodeString(published)
	if err != nil {
		return nil, err
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(random)
	expires := s.now().Add(mobilesession.InviteLifetime).UTC().Truncate(time.Second)
	answer, err := json.Marshal(mobilesession.SelfCodeResponse{
		Endpoint:               endpoint,
		Email:                  email,
		Nonce:                  nonce,
		ConsumerKeyFingerprint: mailbox.ConsumerKeyFingerprint(consumerKey),
		ExpiresAt:              expires,
	})
	if err != nil {
		return nil, err
	}
	return answer, deps.Invites.Issue(ctx, deps.Project.ProjectID, mobilesession.Invite{
		V:         mobilesession.InviteVersion,
		Email:     email,
		NonceHash: mobilesession.InviteNonceHash(nonce),
		ExpiresAt: expires,
		Slot:      mobilesession.InviteSlotSelf,
	})
}

// mobileGoogleCaller verifies the call's Google ID token and returns its address,
// folded to lower case. Only the two audiences gcloud mints for people are taken.
// ErrUnverifiedJob is a caller refused; any other error is keys nobody could read.
func mobileGoogleCaller(ctx context.Context, keys KeySource, r *http.Request, now time.Time) (string, error) {
	email, _, err := mobileGooglePerson(ctx, keys, r, now)
	return email, err
}

// mobileGooglePerson is mobileGoogleCaller with the token's subject beside the address.
func mobileGooglePerson(ctx context.Context, keys KeySource, r *http.Request, now time.Time) (email, sub string, err error) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		return "", "", errors.Join(ErrUnverifiedJob, err)
	}
	claims, email, err := callerClaimsFrom(ctx, keys, tok)
	if err != nil {
		return "", "", err
	}
	if err := checkCallerAudience(claims, GcloudAudience, ADCAudience); err != nil {
		return "", "", err
	}
	if err := checkCallerToken(claims, now); err != nil {
		return "", "", err
	}
	return email, claimString(claims, "sub"), nil
}
