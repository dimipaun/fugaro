package token

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

const (
	serviceRenewBefore = 5 * time.Minute
	serviceRetryEvery  = 10 * time.Second
	serviceMintTimeout = 10 * time.Second
)

// ServiceSession is a service's own sign-in to the database: a custom token it
// signs for its one uid, exchanged for an ID token. It renews on use, because
// Cloud Run gives an idle instance no time to do it in.
type ServiceSession struct {
	cfg        Config
	signer     Signer
	uid, claim string
	project    string

	mu      sync.Mutex
	session *Session
	tried   time.Time
	secrets []string
}

// NewServiceSession is the session of uid, whose one claim names project.
func NewServiceSession(cfg Config, signer Signer, uid, claim, project string) *ServiceSession {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &ServiceSession{cfg: cfg, signer: signer, uid: uid, claim: claim, project: project}
}

// Renew signs in again now.
func (s *ServiceSession) Renew(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renew(ctx)
}

func (s *ServiceSession) renew(ctx context.Context) error {
	now := s.cfg.Now()
	s.tried = now
	payload, err := json.Marshal(map[string]any{
		"iss": s.signer.Email(), "sub": s.signer.Email(), "aud": Audience,
		"iat": now.Unix(), "exp": now.Add(Lifetime).Unix(),
		"uid": s.uid, "claims": map[string]any{s.claim: s.project},
	})
	if err != nil {
		return err
	}
	custom, err := s.signer.SignJWT(ctx, payload)
	if err != nil {
		return err
	}
	if got, err := parseJWT(custom); err != nil || claimString(got, "uid") != s.uid {
		return errors.New("budget token: the signer returned a token for another uid")
	}
	cfg, secrets := s.cfg, []string(nil)
	cfg.Register = func(secret string) { secrets = append(secrets, secret) }
	session, err := Exchange(ctx, cfg, custom)
	if err != nil {
		return err
	}
	s.session, s.secrets = session, secrets
	return nil
}

// Token is the current ID token, renewed when it is about to end, and "" before
// the first sign-in. A renewal that fails leaves the one that still works.
func (s *ServiceSession) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now()
	if (s.session == nil || s.session.Expiry().Sub(now) < serviceRenewBefore) && now.Sub(s.tried) >= serviceRetryEvery {
		ctx, cancel := context.WithTimeout(context.Background(), serviceMintTimeout)
		defer cancel()
		_ = s.renew(ctx)
	}
	if s.session == nil {
		return ""
	}
	return s.session.Token()
}

// Secrets is what the current sign-in must never leave in a log.
func (s *ServiceSession) Secrets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.secrets...)
}
