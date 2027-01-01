package personsession

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/computersession"
)

// Login is one sign-in in progress: the service's challenge and a new device key,
// which is nowhere but here until Store.
type Login struct {
	endpoint, challenge string
	key                 ed25519.PrivateKey
}

// Begin asks endpoint, an https URL with no trailing slash, for a challenge.
func Begin(ctx context.Context, endpoint string) (*Login, error) {
	var c computersession.ChallengeResponse
	if err := post(ctx, endpoint, computersession.RouteChallenge, "", struct{}{}, &c); err != nil {
		return nil, err
	}
	if c.Challenge == "" {
		return nil, errors.New("the sign-in service gave no challenge: try again")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("making this computer's key: %w", err)
	}
	return &Login{endpoint: endpoint, challenge: c.Challenge, key: key}, nil
}

func (l *Login) publicKey() string {
	return base64.RawURLEncoding.EncodeToString(l.key.Public().(ed25519.PublicKey))
}

// Binding is the challenge the browser's assertion must carry.
func (l *Login) Binding() string { return computersession.Binding(l.challenge, l.publicKey()) }

// Finish presents the assertion with one proof: an invitation's nonce, the
// person's Google ID token, or neither for an account that has signed in before.
func (l *Login) Finish(ctx context.Context, assertion, nonce, googleToken, label string) (computersession.LoginResponse, error) {
	var out computersession.LoginResponse
	err := post(ctx, l.endpoint, computersession.RouteLogin, googleToken, computersession.LoginRequest{
		Assertion: assertion, Challenge: l.challenge, DevicePublicKey: l.publicKey(), Nonce: nonce, Label: label,
	}, &out)
	if err != nil {
		return out, err
	}
	if out.GCPProject == "" || out.APIKey == "" {
		return out, errors.New("the sign-in service's answer is incomplete: ask an admin to run fugaro update")
	}
	return out, check(out.Tokens)
}

func (l *Login) record(a computersession.LoginResponse, id string) record {
	return record{
		V: recordVersion, ID: id, Endpoint: l.endpoint, GCPProject: a.GCPProject, Key: l.key.Seed(),
		RefreshToken: a.RefreshToken, Role: a.Role, Email: a.Email, Sub: a.Sub, APIKey: a.APIKey,
	}
}

// Store makes the answer this computer's session. One held from the same service
// is replaced and ended; one from another service is refused, because the project
// ID is only what this service says it is.
func (l *Login) Store(ctx context.Context, a computersession.LoginResponse) error {
	store := Keychain()
	release, err := lockProject(ctx, a.GCPProject)
	if err != nil {
		return err
	}
	defer release()
	old, had, err := readRecord(ctx, store, a.GCPProject)
	if err != nil {
		return err
	}
	if had && old.Endpoint != l.endpoint {
		return errors.New("this computer is signed in to that project at another address: run fugaro logout first")
	}
	if had {
		if err := removeTokens(ctx, store, old); err != nil {
			return err
		}
	}
	if err := newSession(store, l.record(a, rand.Text())).adopt(ctx, a.Tokens); err != nil {
		return err
	}
	if had {
		// The service forgets an idle session by itself, so a failure is harmless.
		_ = postLogout(ctx, old)
	}
	return nil
}

// Abandon ends a session that could not be kept.
func (l *Login) Abandon(ctx context.Context, a computersession.LoginResponse) error {
	if a.RefreshToken == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
	defer cancel()
	return postLogout(ctx, l.record(a, ""))
}

// Logout ends this computer's session for a GCP project here and at the service.
// had is false where there was none. told is why the service may not know: the
// session is gone from this computer all the same.
func Logout(ctx context.Context, gcpProject string) (had bool, told, err error) {
	store := Keychain()
	release, err := lockProject(ctx, gcpProject)
	if err != nil {
		return false, nil, err
	}
	defer release()
	rec, had, err := readRecord(ctx, store, gcpProject)
	if err != nil {
		return false, nil, err
	}
	if !had {
		// What is there, if anything, is not a session this release reads.
		return false, nil, removeAll(ctx, store, record{GCPProject: gcpProject})
	}
	told = postLogout(ctx, rec)
	if errors.Is(told, ErrSignInAgain) {
		told = nil
	}
	return true, told, removeAll(context.WithoutCancel(ctx), store, rec)
}
