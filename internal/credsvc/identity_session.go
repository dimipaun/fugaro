package credsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

type publicServiceVerifier interface {
	VerifyPublicService(ctx context.Context, tok string) (string, error)
}

// identitySession signs for the installation's public service, which anybody on
// the internet can call and which therefore holds no signing right: whoever
// breaks into it gets a phone's or a computer's session here, and never a run's.
func (s *Server) identitySession(ctx context.Context, w http.ResponseWriter, r *http.Request, signer token.Signer) {
	auth, ok := s.cfg.Auth.(publicServiceVerifier)
	if !ok {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "this service cannot verify the public service")
		return
	}
	tok, err := bearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, identitywire.RefusalCallerNotAdmitted, err.Error())
		return
	}
	caller, err := auth.VerifyPublicService(ctx, tok)
	if err != nil {
		s.refuseIdentityCaller(w, "this route answers the installation's public service alone", err)
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		s.refuse(w, StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	var req identitywire.SessionRequest
	err = identitywire.DecodeStrict(cl.body, &req)
	if err == nil {
		err = req.Validate()
	}
	if err == nil && req.Kind == identitywire.SessionDevice && !token.ValidDeviceUID(req.UID) {
		err = token.ErrDeviceUID
	}
	if role := access.Role(req.Role); err == nil && role != "" && !role.Valid() {
		err = errors.New("the role is not one of the roster's")
	}
	if err != nil {
		s.refuse(w, StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	now := s.now()
	answer := identitywire.SessionResponse{ExpiresAt: now.Add(token.Lifetime)}
	if req.Kind == identitywire.SessionService {
		project, ok := installationProject(s)
		if !ok {
			s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the installation's own project could not be read")
			return
		}
		answer.Token, err = token.MintService(ctx, signer, rules.PublicServiceUID, rules.PublicServiceClaim, project, now)
	} else {
		var dev token.DeviceToken
		dev, err = token.MintDeviceForUID(ctx, signer, req.UID, req.Role, now)
		answer.Token = dev.Token
	}
	if err != nil {
		s.identityMintFailed(w, err)
		return
	}
	s.log.Info("credsvc: a session token was issued", "caller", caller, "kind", string(req.Kind), "device", req.UID)
	body, err := json.Marshal(answer)
	if err != nil {
		s.identityAnswerFailed(w, err)
		return
	}
	writeSlipAnswer(w, body)
}

// VerifyPublicService admits the installation's public service by its own
// account and nobody else.
func (a *Authenticator) VerifyPublicService(ctx context.Context, tok string) (string, error) {
	return a.verifyOneAccount(ctx, tok, a.cfg.PublicServiceAccount, "public service")
}

const (
	maxSessionAnswerBytes = 16 << 10
	sessionSignTimeout    = 30 * time.Second
)

// SessionSigner asks the credentials service for the tokens the public service
// hands out and signs in to the database with.
type SessionSigner struct {
	// URL is the credentials service's own.
	URL string
	// IDToken answers the public service's own Google ID token for URL.
	IDToken func(ctx context.Context, audience string) (string, error)
	Client  *http.Client
}

// Mint answers the custom token for one device's uid (C1's Minter).
func (c SessionSigner) Mint(ctx context.Context, req mobilesession.MintRequest) (mobilesession.CustomToken, error) {
	ans, err := c.ask(ctx, identitywire.SessionRequest{Kind: identitywire.SessionDevice, UID: req.UID, Role: string(req.Role)})
	return mobilesession.CustomToken{Token: ans.Token, ExpiresAt: ans.ExpiresAt}, err
}

// MintService answers the public service's own custom token.
func (c SessionSigner) MintService(ctx context.Context) (string, error) {
	ans, err := c.ask(ctx, identitywire.SessionRequest{Kind: identitywire.SessionService})
	return ans.Token, err
}

func (c SessionSigner) ask(ctx context.Context, req identitywire.SessionRequest) (identitywire.SessionResponse, error) {
	fail := func(err error) (identitywire.SessionResponse, error) { return identitywire.SessionResponse{}, err }
	ctx, cancel := context.WithTimeout(ctx, sessionSignTimeout)
	defer cancel()
	own, err := c.IDToken(ctx, c.URL)
	if err != nil {
		return fail(fmt.Errorf("no identity token to ask the credentials service with: %w", err))
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return fail(err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.URL, "/")+identitywire.SessionPath, bytes.NewReader(raw))
	if err != nil {
		return fail(errors.New("the credentials service's address is not usable"))
	}
	hr.Header.Set("Content-Type", contentTypeJSON)
	hr.Header.Set("Authorization", "Bearer "+own)
	resp, err := upstreamClient(c.Client).Do(hr)
	if err != nil {
		return fail(errors.New("the credentials service could not be reached"))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSessionAnswerBytes))
	if err != nil {
		return fail(errors.New("the credentials service's answer could not be read"))
	}
	if resp.StatusCode != http.StatusOK {
		if e, err := ReadWireError(resp.StatusCode, body); err == nil {
			return fail(fmt.Errorf("the credentials service signed nothing: %d %s", resp.StatusCode, e.Error))
		}
		return fail(fmt.Errorf("the credentials service signed nothing: %d", resp.StatusCode))
	}
	var ans identitywire.SessionResponse
	if json.Unmarshal(body, &ans) != nil || ans.Token == "" {
		return fail(errors.New("the credentials service's answer holds no token"))
	}
	return ans, nil
}
