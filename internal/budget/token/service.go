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
	// The signer may have to start first: it keeps no instance warm.
	serviceMintTimeout = 30 * time.Second
)

// MintService signs the custom token of a service's own sign-in to the database:
// its one uid, whose one claim names project.
func MintService(ctx context.Context, signer Signer, uid, claim, project string, now time.Time) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"iss": signer.Email(), "sub": signer.Email(), "aud": Audience,
		"iat": now.Unix(), "exp": now.Add(Lifetime).Unix(),
		"uid": uid, "claims": map[string]any{claim: project},
	})
	if err != nil {
		return "", err
	}
	custom, err := signer.SignJWT(ctx, payload)
	if err != nil {
		return "", err
	}
	if got, err := parseJWT(custom); err != nil || claimString(got, "uid") != uid {
		return "", errors.New("budget token: the signer returned a token for another uid")
	}
	return custom, nil
}

// ServiceSession is a service's own sign-in to the database: a custom token
// another service signs for it, exchanged for an ID token. It renews on use,
// because Cloud Run gives an idle instance no time to do it in.
type ServiceSession struct {
	cfg  Config
	mint func(context.Context) (string, error)

	mu      sync.Mutex
	session *Session
	tried   time.Time
	secrets []string
}

// NewServiceSession is the session of the custom tokens mint answers.
func NewServiceSession(cfg Config, mint func(context.Context) (string, error)) *ServiceSession {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &ServiceSession{cfg: cfg, mint: mint}
}

// Renew signs in again now.
func (s *ServiceSession) Renew(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renew(ctx)
}

func (s *ServiceSession) renew(ctx context.Context) error {
	s.tried = s.cfg.Now()
	custom, err := s.mint(ctx)
	if err != nil {
		return err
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
