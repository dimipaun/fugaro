package runner

// This file is the storage route's clock half: a run outlives the one-hour
// Firebase ID token it bootstrapped with, so the ask for its storage token
// refreshes that identity before it presents it. The service verifies the
// run by that token (C1.10), and a past-the-hour ask that presented the
// bootstrapped one would be refused 403 -- every read and write of a run
// longer than an hour, its last result.json among them.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// fixedClock is a clock a test moves by hand: the run's own clock and the
// identity provider's are the same one, because the run's session judges the
// ID token's expiry with it (budget.Config.Now) and the provider stamps the
// token with it.
type fixedClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *fixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *fixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// storageAskFake is the credentials service's storage route: it records the
// run identity the ask presented and answers a storage token cut to the
// fixture's own prefixes, the way the real route does.
type storageAskFake struct {
	srv *httptest.Server

	mu     sync.Mutex
	runIDs []string
}

func newStorageAskFake(t *testing.T) *storageAskFake {
	t.Helper()
	f := &storageAskFake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != storageTokenPath {
			t.Errorf("the storage ask reached %s, want %s", r.URL.Path, storageTokenPath)
		}
		f.mu.Lock()
		f.runIDs = append(f.runIDs, r.Header.Get(github.ServiceHeaderRunIdentity))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(identitywire.StorageTokenAnswer{
			Token:     "fixture-storage-token-0a1b2c3d-not-a-credential",
			ExpiresAt: time.Now().Add(30 * time.Minute),
			Prefixes:  identitywire.StoragePrefixes(svcSlug),
		})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *storageAskFake) presented() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runIDs...)
}

// TestStorageAskRefreshesTheRunIdentityPastTheHour: the identity a run
// bootstrapped with lives one hour, and the ask for its storage token
// refreshes it once it is close to expiry, the way the budget session
// refreshes its own. Without the refresh the second ask presents the expired
// token and the real service refuses it 403.
//
// Red step: with storageToken back on runIDToken (no refresh), the second
// ask's run identity is the first exchange's token, expired on the clock both
// the run and the provider share, and the assertions below fail.
func TestStorageAskRefreshesTheRunIdentityPastTheHour(t *testing.T) {
	ctx := context.Background()
	clk := &fixedClock{at: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}

	iam := gcpfake.NewIAMCredentials(t)
	iam.AddSigner(svcSignerEmail)
	itk := gcpfake.NewIdentityToolkit(t, iam, svcAPIKey, svcProject)
	itk.SetClock(clk.Now)
	signer, err := token.NewIAMSigner(svcSignerEmail,
		oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	custom, err := token.MintAt(ctx, signer, token.Claims{
		Slug: svcSlug, Run: svcRunID, FX: token.ExpiryFX(clk.Now(), 3*time.Hour), FP: svcProject, RB: "owner@example.invalid",
	}, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, err := token.Exchange(ctx, token.Config{
		APIKey: svcAPIKey, IdentityURL: itk.URL, SecureTokenURL: itk.URL,
		Now: clk.Now, Register: func(string) {},
	}, custom)
	if err != nil {
		t.Fatalf("exchanging the run's identity: %v", err)
	}
	booted := id.Token()
	if booted == "" {
		t.Fatal("the run's bootstrapped identity is empty")
	}

	svc := newStorageAskFake(t)
	meta := gitMetadataFake(t, gitServiceIDToken)
	r := svcRun(t, "api-key", func(r *run) {
		r.slug, r.runID = svcSlug, svcRunID
		r.ident.tok = id
		r.d.Now = clk.Now
		r.d.Env = []string{
			credentialsServiceURLEnv + "=" + svc.srv.URL,
			metadataHostEnv + "=" + strings.TrimPrefix(meta.URL, "http://"),
		}
	})

	if _, _, err := r.storageToken(ctx, svc.srv.URL); err != nil {
		t.Fatalf("the run's first storage ask: %v", err)
	}
	if got := svc.presented(); len(got) != 1 || got[0] != booted {
		t.Fatalf("the first ask presented %v, want the bootstrapped identity", got)
	}

	// The run outlives its identity token: the same clock the provider stamps
	// tokens with moves past the hour the token was good for.
	clk.Advance(61 * time.Minute)
	if _, err := itk.IDTokenClaims(booted); err == nil {
		t.Fatal("the bootstrapped identity is not expired on the advanced clock; the test proves nothing")
	}

	if _, _, err := r.storageToken(ctx, svc.srv.URL); err != nil {
		t.Fatalf("the run's storage ask past the hour: %v", err)
	}
	got := svc.presented()
	if len(got) != 2 {
		t.Fatalf("the storage route was asked %d times, want two", len(got))
	}
	if got[1] == booted {
		t.Fatal("the ask past the hour presented the expired bootstrapped identity: the service would refuse it 403")
	}
	if _, err := itk.IDTokenClaims(got[1]); err != nil {
		t.Fatalf("the ask past the hour presented an identity the provider refuses: %v", err)
	}
	if n := itk.Refreshes(); n != 1 {
		t.Fatalf("the identity was refreshed %d times, want the one the second ask needed", n)
	}
}

// TestStorageAskReusesALiveIdentity: an ask while the identity still has life
// presents the same token and asks for no refresh, so an ordinary run makes
// no additional call to the identity provider.
func TestStorageAskReusesALiveIdentity(t *testing.T) {
	ctx := context.Background()
	clk := &fixedClock{at: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}

	iam := gcpfake.NewIAMCredentials(t)
	iam.AddSigner(svcSignerEmail)
	itk := gcpfake.NewIdentityToolkit(t, iam, svcAPIKey, svcProject)
	itk.SetClock(clk.Now)
	signer, err := token.NewIAMSigner(svcSignerEmail,
		oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	custom, err := token.MintAt(ctx, signer, token.Claims{
		Slug: svcSlug, Run: svcRunID, FX: token.ExpiryFX(clk.Now(), 3*time.Hour), FP: svcProject, RB: "owner@example.invalid",
	}, clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, err := token.Exchange(ctx, token.Config{
		APIKey: svcAPIKey, IdentityURL: itk.URL, SecureTokenURL: itk.URL,
		Now: clk.Now, Register: func(string) {},
	}, custom)
	if err != nil {
		t.Fatalf("exchanging the run's identity: %v", err)
	}

	svc := newStorageAskFake(t)
	meta := gitMetadataFake(t, gitServiceIDToken)
	r := svcRun(t, "api-key", func(r *run) {
		r.slug, r.runID = svcSlug, svcRunID
		r.ident.tok = id
		r.d.Now = clk.Now
		r.d.Env = []string{
			credentialsServiceURLEnv + "=" + svc.srv.URL,
			metadataHostEnv + "=" + strings.TrimPrefix(meta.URL, "http://"),
		}
	})

	clk.Advance(time.Minute)
	if _, _, err := r.storageToken(ctx, svc.srv.URL); err != nil {
		t.Fatalf("the run's storage ask: %v", err)
	}
	if got := svc.presented(); len(got) != 1 || got[0] != id.Token() {
		t.Fatalf("the ask presented %v, want the live bootstrapped identity", got)
	}
	if n := itk.Refreshes(); n != 0 {
		t.Fatalf("the identity was refreshed %d times, want none while the token has life", n)
	}
}
