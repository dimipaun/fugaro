// Package personsession is a signed-in computer's session, `fugaro login`: it
// keeps the device key and the refresh token in the OS keychain and answers the
// short-lived tokens a command needs, renewing them as they end. The contract
// with the service is internal/computersession.
package personsession

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
)

// now is the clock, which a test moves. Expiries are compared as wall time, so a
// laptop that slept finds its token ended.
var now = func() time.Time { return time.Now().Round(0) }

// Session is safe for concurrent use, and any number of processes may hold the
// same one.
type Session struct {
	store keychain.Store

	mu  sync.Mutex
	rec record
	// held is this process's copy of the cached tokens by kind, so that a call
	// runs no keychain program.
	held map[string]cached
}

// Open reads this computer's session for a GCP project, and answers false where
// there is none. An error wrapping keychain.ErrBackend is a computer with no
// keychain, which holds no session either.
func Open(ctx context.Context, gcpProject string) (*Session, bool, error) {
	store := Keychain()
	rec, ok, err := readRecord(ctx, store, gcpProject)
	if !ok {
		return nil, false, err
	}
	return newSession(store, rec), true, nil
}

func newSession(store keychain.Store, rec record) *Session {
	return &Session{store: store, rec: rec, held: map[string]cached{}}
}

// Role is the person's role as of the last refresh.
func (s *Session) Role() access.Role {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rec.Role
}

// Person is who signed in: the address and the numeric Google id.
func (s *Session) Person() (email, sub string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rec.Email, s.rec.Sub
}

// TokenSource answers the shared account's access token, renewing it within two
// minutes of its end.
func (s *Session) TokenSource(ctx context.Context) oauth2.TokenSource {
	return accessSource{ctx: ctx, s: s}
}

type accessSource struct {
	ctx context.Context
	s   *Session
}

func (a accessSource) Token() (*oauth2.Token, error) {
	c, err := a.s.token(a.ctx, kindAccess)
	if err != nil {
		return nil, err
	}
	return &oauth2.Token{AccessToken: c.Token, TokenType: "Bearer", Expiry: time.Unix(c.Expires, 0)}, nil
}

// FrontDoorToken is the ID token that opens a private service's Cloud Run door.
// It names the shared account and nobody else.
func (s *Session) FrontDoorToken(ctx context.Context, service string) (string, error) {
	c, err := s.token(ctx, kindDoor(strings.TrimSuffix(service, "/")))
	return c.Token, err
}

// PersonToken is the Firebase ID token that names the person.
func (s *Session) PersonToken(ctx context.Context) (string, error) {
	c, err := s.token(ctx, kindPerson)
	return c.Token, err
}

func (s *Session) token(ctx context.Context, kind string) (cached, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.lookup(ctx, kind); ok {
		return c, nil
	}
	return s.refresh(ctx, kind)
}

// lookup finds a token still good, here or in the keychain another process wrote.
func (s *Session) lookup(ctx context.Context, kind string) (cached, bool) {
	if c := s.held[kind]; c.good() {
		return c, true
	}
	var c cached
	// A cache that cannot be read is a refresh and not a failure.
	if ok, err := get(ctx, s.store, s.rec.GCPProject, kind, &c); err != nil || !ok || c.ID != s.rec.ID || !c.good() {
		return cached{}, false
	}
	s.held[kind] = c
	return c, true
}

// refresh spends the refresh token for a new set and answers the one of kind.
func (s *Session) refresh(ctx context.Context, kind string) (cached, error) {
	release, err := lockProject(ctx, s.rec.GCPProject)
	if err != nil {
		return cached{}, err
	}
	defer release()
	rec, ok, err := readRecord(ctx, s.store, s.rec.GCPProject)
	switch {
	case err != nil:
		return cached{}, err
	case !ok:
		return cached{}, fmt.Errorf("%w: run fugaro login", ErrSignInAgain)
	case rec.Sub != s.rec.Sub:
		// This command already acts as the first person.
		return cached{}, errors.New("another account signed in on this computer: run the command again")
	}
	if rec.ID != s.rec.ID {
		s.held = map[string]cached{}
	}
	s.rec = rec
	if c, ok := s.lookup(ctx, kind); ok {
		return c, nil
	}
	tokens, err := postRefresh(ctx, rec)
	if err != nil {
		// The stored token stays: the service takes it again until its successor
		// is used, so an answer that was lost costs nothing.
		return cached{}, err
	}
	if err := check(tokens); err != nil {
		return cached{}, err
	}
	if tokens.Sub != rec.Sub {
		return cached{}, errors.New("the sign-in service answered for another person: run fugaro login")
	}
	if err := s.adopt(ctx, tokens); err != nil {
		return cached{}, err
	}
	return s.want(ctx, kind, tokens)
}

func check(t computersession.Tokens) error {
	if t.RefreshToken == "" || t.AccessToken == "" || t.Sub == "" || t.Email == "" || t.ExpiresAt.IsZero() || !t.Role.Valid() {
		return errors.New("the sign-in service's answer is incomplete: try again")
	}
	return nil
}

// adopt stores the successor before any token of the answer is kept or used.
func (s *Session) adopt(ctx context.Context, t computersession.Tokens) error {
	next := s.rec
	next.RefreshToken, next.Role, next.Email, next.Sub = t.RefreshToken, t.Role, t.Email, t.Sub
	next.Services = nil
	for service := range t.FrontDoor {
		next.Services = append(next.Services, strings.TrimSuffix(service, "/"))
	}
	if err := put(ctx, s.store, next.GCPProject, kindSession, next); err != nil {
		return fmt.Errorf("storing the session: %w", err)
	}
	s.rec = next
	// The bound holds for a clock behind the service's.
	end := now().Add(computersession.AccessTokenLifetime)
	if t.ExpiresAt.Before(end) {
		end = t.ExpiresAt
	}
	s.keep(ctx, kindAccess, t.AccessToken, end)
	for service, tok := range t.FrontDoor {
		s.keep(ctx, kindDoor(strings.TrimSuffix(service, "/")), tok, idTokenEnd(tok, end))
	}
	return nil
}

// want is the token of kind just after a refresh. The person's is exchanged only
// when none is held, since it outlives six access tokens.
func (s *Session) want(ctx context.Context, kind string, t computersession.Tokens) (cached, error) {
	failed := errors.New("the sign-in service gave no identity token: ask an admin to run fugaro update")
	if _, ok := s.lookup(ctx, kindPerson); !ok && t.CustomToken != "" {
		tok, end, err := exchange(ctx, s.rec.APIKey, t.CustomToken)
		if err == nil {
			s.keep(ctx, kindPerson, tok, end)
		}
		failed = err
	}
	// Held and not good(): one lent for less than the margin is still used, but
	// one that has ended is not.
	if c := s.held[kind]; c.Token != "" && now().Before(time.Unix(c.Expires, 0)) {
		return c, nil
	}
	switch {
	case kind == kindPerson && failed != nil:
		return cached{}, failed
	case kind == kindAccess || kind == kindPerson:
		return cached{}, errors.New("the token just lent has already ended: check this computer's clock")
	}
	return cached{}, errors.New("the session opens no such service: ask an admin to run fugaro update")
}

// keep holds a token here and offers it to the next command. A token the keychain
// does not take costs that command a refresh.
func (s *Session) keep(ctx context.Context, kind, tok string, end time.Time) {
	c := cached{ID: s.rec.ID, Token: tok, Expires: end.Unix()}
	s.held[kind] = c
	if tok != "" {
		_ = put(ctx, s.store, s.rec.GCPProject, kind, c)
	}
}

// idTokenEnd is a token's own exp, or otherwise where it has none to read.
func idTokenEnd(tok string, otherwise time.Time) time.Time {
	var claims struct {
		Exp int64 `json:"exp"`
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return otherwise
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(raw, &claims) != nil || claims.Exp == 0 {
		return otherwise
	}
	return time.Unix(claims.Exp, 0)
}
