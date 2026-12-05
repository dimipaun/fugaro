package token_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const (
	signerEmail = "fugaro-token-signer@aurora-fp.iam.gserviceaccount.com"
	apiKey      = "AIzaSyFakeWebApiKeyForTests000000000"
	launcherTok = "ya29.launcher-access-token-for-tests"
)

var t0 = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

type env struct {
	iam    *gcpfake.IAMCredentials
	itk    *gcpfake.IdentityToolkit
	signer *token.IAMSigner
	now    func() time.Time
	setNow func(time.Time)

	mu      sync.Mutex
	secrets []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{}
	cur := t0
	var cmu sync.Mutex
	e.now = func() time.Time { cmu.Lock(); defer cmu.Unlock(); return cur }
	e.setNow = func(v time.Time) { cmu.Lock(); defer cmu.Unlock(); cur = v }
	e.iam = gcpfake.NewIAMCredentials(t)
	e.iam.AddSigner(signerEmail)
	e.itk = gcpfake.NewIdentityToolkit(t, e.iam, apiKey, "aurora-fp")
	e.itk.SetClock(e.now)
	s, err := token.NewIAMSigner(signerEmail, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: launcherTok}), token.WithIAMEndpoint(e.iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	e.signer = s
	return e
}

func (e *env) register(s string) { e.mu.Lock(); e.secrets = append(e.secrets, s); e.mu.Unlock() }

func (e *env) registered() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.secrets...)
}

func (e *env) cfg() token.Config {
	return token.Config{APIKey: apiKey, IdentityURL: e.itk.URL, SecureTokenURL: e.itk.URL, Now: e.now, Register: e.register}
}

func claims() token.Claims {
	return token.Claims{Slug: "aurora-app", Run: "20261002-120000-ab12", FX: token.ExpiryFX(t0, 2*time.Hour+2*time.Minute),
		FP: "aurora", RB: "dev@example.invalid"}
}

func (e *env) mint(t *testing.T, c token.Claims, now time.Time) string {
	t.Helper()
	tok, err := token.MintAt(context.Background(), e.signer, c, now)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func payload(t *testing.T, jwt string) map[string]any {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(strings.Split(jwt, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMintClaims(t *testing.T) {
	e := newEnv(t)
	c := claims()
	tok := e.mint(t, c, t0)
	calls := e.iam.SignCalls()
	if len(calls) != 1 {
		t.Fatalf("signJwt calls = %d", len(calls))
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(calls[0].Payload), &p); err != nil {
		t.Fatal(err)
	}
	if p["iss"] != signerEmail || p["sub"] != signerEmail {
		t.Fatalf("iss/sub = %v/%v", p["iss"], p["sub"])
	}
	if p["aud"] != "https://identitytoolkit.googleapis.com/google.identity.identitytoolkit.v1.IdentityToolkit" {
		t.Fatalf("aud = %v", p["aud"])
	}
	if p["uid"] != "r~aurora-app~20261002-120000-ab12" {
		t.Fatalf("uid = %v", p["uid"])
	}
	if int64(p["iat"].(float64)) != t0.Unix() || int64(p["exp"].(float64)) != t0.Add(time.Hour).Unix() {
		t.Fatalf("iat/exp = %v/%v, want %d/+1h", p["iat"], p["exp"], t0.Unix())
	}
	cl := p["claims"].(map[string]any)
	want := map[string]any{"fs": "aurora-app", "fr": "20261002-120000-ab12", "fp": "aurora", "rb": "dev@example.invalid",
		"fx": float64(t0.Add(2*time.Hour + 2*time.Minute + time.Hour + 5*time.Minute).UnixMilli())}
	if len(cl) != len(want) {
		t.Fatalf("claims = %v, want exactly %v", cl, want)
	}
	for k, v := range want {
		if cl[k] != v {
			t.Errorf("claim %s = %v, want %v", k, cl[k], v)
		}
	}
	if got := payload(t, tok)["uid"]; got != p["uid"] {
		t.Fatalf("token uid = %v", got)
	}
}

// TestMintCarriesBranchAndPRClaims: a launcher that binds the run to a branch
// and to pull requests mints those claims (fb, fpr, G6), and they travel to
// the signer as the JSON types the wire names them by.
func TestMintCarriesBranchAndPRClaims(t *testing.T) {
	e := newEnv(t)
	c := claims()
	c.Branch = "fugaro/20261002-120000-ab12"
	c.PRs = []int{7, 8}
	cl := payload(t, e.mint(t, c, t0))["claims"].(map[string]any)
	if cl["fb"] != c.Branch {
		t.Errorf("fb = %v, want %q", cl["fb"], c.Branch)
	}
	prs, ok := cl["fpr"].([]any)
	if !ok || len(prs) != 2 || prs[0].(float64) != 7 || prs[1].(float64) != 8 {
		t.Errorf("fpr = %v, want [7 8]", cl["fpr"])
	}
}

// TestSessionClaimsReadsBranchAndPRs: the claims the launcher minted come back
// out of the session (B1.7 consumes them), and a mint that named none reads
// back empty rather than as a zero PR.
func TestSessionClaimsReadsBranchAndPRs(t *testing.T) {
	e := newEnv(t)
	c := claims()
	c.Branch = "fugaro/20261002-115959-ab12"
	c.PRs = []int{3}
	s, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	got := s.Claims()
	if got.Branch != c.Branch {
		t.Errorf("branch = %q, want %q", got.Branch, c.Branch)
	}
	if len(got.PRs) != 1 || got.PRs[0] != 3 {
		t.Errorf("prs = %v, want [3]", got.PRs)
	}

	plain, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, claims(), t0))
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Claims(); got.Branch != "" || len(got.PRs) != 0 {
		t.Errorf("an identity minted without the claims reads back %q/%v", got.Branch, got.PRs)
	}
}

// TestClaimsPRsAtMostFour: the fpr claim names at most MaxPRs pull requests,
// each positive. A mint that would exceed either bound is refused before the
// signer is called, so nothing is signed for a claim the service would refuse.
func TestClaimsPRsAtMostFour(t *testing.T) {
	e := newEnv(t)
	mut := func(f func(*token.Claims)) token.Claims { c := claims(); f(&c); return c }
	for name, c := range map[string]token.Claims{
		"five pull requests": mut(func(c *token.Claims) { c.PRs = []int{1, 2, 3, 4, 5} }),
		"a zero pull request": mut(func(c *token.Claims) {
			c.PRs = []int{1, 0}
		}),
		"a negative pull request": mut(func(c *token.Claims) {
			c.PRs = []int{-1}
		}),
	} {
		if _, err := token.MintAt(context.Background(), e.signer, c, t0); err == nil {
			t.Errorf("%s: minted", name)
		}
	}
	if n := len(e.iam.SignCalls()); n != 0 {
		t.Fatalf("a refused mint still called signJwt %d times", n)
	}
	ok := claims()
	ok.PRs = []int{1, 2, 3, 4}
	if _, err := token.MintAt(context.Background(), e.signer, ok, t0); err != nil {
		t.Fatalf("four pull requests refused: %v", err)
	}
}

func TestExpiryFXFormula(t *testing.T) {
	got := token.ExpiryFX(t0, 90*time.Minute)
	if want := t0.Add(90*time.Minute + time.Hour + 5*time.Minute); !got.Equal(want) {
		t.Fatalf("fx = %v, want %v", got, want)
	}
}

func TestMintRefusesBadClaims(t *testing.T) {
	e := newEnv(t)
	good := claims()
	mut := func(f func(*token.Claims)) token.Claims { c := good; f(&c); return c }
	for name, c := range map[string]token.Claims{
		"empty slug":         mut(func(c *token.Claims) { c.Slug = "" }),
		"tilde in slug":      mut(func(c *token.Claims) { c.Slug = "a~b" }),
		"tilde in run":       mut(func(c *token.Claims) { c.Run = "b~c" }),
		"slash in run":       mut(func(c *token.Claims) { c.Run = "a/b" }),
		"space in slug":      mut(func(c *token.Claims) { c.Slug = "a b" }),
		"dotdot":             mut(func(c *token.Claims) { c.Run = ".." }),
		"newline in rb":      mut(func(c *token.Claims) { c.RB = "a\nb" }),
		"empty rb":           mut(func(c *token.Claims) { c.RB = "" }),
		"empty fp":           mut(func(c *token.Claims) { c.FP = "" }),
		"fx in the past":     mut(func(c *token.Claims) { c.FX = t0.Add(-time.Second) }),
		"fx unbounded":       mut(func(c *token.Claims) { c.FX = t0.Add(365 * 24 * time.Hour) }),
		"uid over 128 bytes": mut(func(c *token.Claims) { c.Slug = strings.Repeat("s", 100); c.Run = strings.Repeat("r", 40) }),
		"branch over the field length": mut(func(c *token.Claims) {
			c.Branch = "fugaro/" + strings.Repeat("b", 300)
		}),
		"control character in branch": mut(func(c *token.Claims) { c.Branch = "fugaro/20261002-120000-ab12\n" }),
		"branch not UTF-8":            mut(func(c *token.Claims) { c.Branch = "fugaro/\xff" }),
	} {
		if _, err := token.MintAt(context.Background(), e.signer, c, t0); err == nil {
			t.Errorf("%s: minted", name)
		}
	}
	if n := len(e.iam.SignCalls()); n != 0 {
		t.Fatalf("a refused mint still called signJwt %d times", n)
	}
}

func TestMintSignsAsSigner(t *testing.T) {
	e := newEnv(t)
	e.mint(t, claims(), t0)
	calls := e.iam.SignCalls()
	if len(calls) != 1 || calls[0].Signer != signerEmail {
		t.Fatalf("calls = %+v", calls)
	}
	// The launcher's own credential calls signJwt; nothing else was asked of
	// IAM (the fake fails the test on any other call, generateAccessToken
	// included), so no access token was requested for the signer.
	if calls[0].Authorization != "Bearer "+launcherTok {
		t.Fatalf("Authorization = %q", calls[0].Authorization)
	}
	for _, r := range e.iam.Requests() {
		if !strings.HasSuffix(r.Path, ":signJwt") {
			t.Fatalf("unexpected call %s", r.Path)
		}
	}
}

func TestMintNotMinterIsTyped(t *testing.T) {
	e := newEnv(t)
	e.iam.Refuse(403, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "Permission 'iam.serviceAccounts.signJwt' denied")
	_, err := token.MintAt(context.Background(), e.signer, claims(), t0) // not Mint: claims() fixes fx at t0+3h, which the wall clock passes
	if !errors.Is(err, token.ErrNotMinter) {
		t.Fatalf("err = %v", err)
	}
	e.iam.Refuse(503, "UNAVAILABLE", "", "later")
	if _, err := token.MintAt(context.Background(), e.signer, claims(), t0); !errors.Is(err, token.ErrUnavailable) {
		t.Fatalf("503: err = %v", err)
	}
}

func TestNewIAMSignerRefusesOddEmails(t *testing.T) {
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "x"})
	for _, bad := range []string{"", "a@example.com", "a/../b@p.iam.gserviceaccount.com", "a@p.iam.gserviceaccount.com/x", "A@p.iam.gserviceaccount.com"} {
		if _, err := token.NewIAMSigner(bad, ts); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestRetryMintsFresh(t *testing.T) {
	e := newEnv(t)
	first := e.mint(t, claims(), t0)
	later := t0.Add(7 * time.Minute)
	second := e.mint(t, claims(), later)
	if first == second {
		t.Fatal("a retry reused the first token")
	}
	p1, p2 := payload(t, first), payload(t, second)
	if p2["iat"].(float64) <= p1["iat"].(float64) || p2["exp"].(float64) <= p1["exp"].(float64) {
		t.Fatalf("second token not fresher: %v vs %v", p1, p2)
	}
	e.setNow(later)
	if _, err := token.Exchange(context.Background(), e.cfg(), second); err != nil {
		t.Fatalf("the fresh token does not exchange: %v", err)
	}
}

func TestExchangeGivesTheRunsIdentity(t *testing.T) {
	e := newEnv(t)
	c := claims()
	s, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	if s.UID() != c.UID() {
		t.Fatalf("uid %q", s.UID())
	}
	cl, err := e.itk.IDTokenClaims(s.Token())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]any{"fs": c.Slug, "fr": c.Run, "fp": c.FP, "rb": c.RB, "fx": float64(c.FX.UnixMilli()), "user_id": c.UID()} {
		if cl[k] != v {
			t.Errorf("%s = %v, want %v", k, cl[k], v)
		}
	}
	if !s.Expiry().Equal(t0.Add(time.Hour)) {
		t.Fatalf("expiry %v", s.Expiry())
	}
}

func TestExchangeOlderThanOneHourExpired(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(t, claims(), t0)
	e.setNow(t0.Add(61 * time.Minute))
	var results []error
	cfg := e.cfg()
	cfg.OnResult = func(_ string, err error) { results = append(results, err) }
	_, err := token.Exchange(context.Background(), cfg, tok)
	if !errors.Is(err, token.ErrTokenExpired) {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.itk.Requests()); n != 0 {
		t.Fatalf("an expired token reached Google (%d requests)", n)
	}
	if len(results) != 1 || !errors.Is(results[0], token.ErrTokenExpired) {
		t.Fatalf("OnResult = %v", results)
	}
	// Just inside the hour still works.
	e.setNow(t0.Add(59 * time.Minute))
	if _, err := token.Exchange(context.Background(), e.cfg(), tok); err != nil {
		t.Fatalf("59 minutes: %v", err)
	}
}

func TestExchangeRefusals(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(t, claims(), t0)
	cfg := e.cfg()
	cfg.APIKey = "AIzaWrongKeyWrongKeyWrongKey"
	if _, err := token.Exchange(context.Background(), cfg, tok); !errors.Is(err, token.ErrTokenInvalid) {
		t.Fatalf("wrong key: %v", err)
	}
	// A token whose claims were changed after signing.
	parts := strings.Split(tok, ".")
	p := payload(t, tok)
	p["claims"].(map[string]any)["fs"] = "victim-app"
	raw, _ := json.Marshal(p)
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString(raw) + "." + parts[2]
	if _, err := token.Exchange(context.Background(), e.cfg(), tampered); !errors.Is(err, token.ErrTokenInvalid) {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := token.Exchange(context.Background(), e.cfg(), "garbage"); !errors.Is(err, token.ErrTokenInvalid) {
		t.Fatalf("garbage: %v", err)
	}
	cfg = e.cfg()
	cfg.APIKey = ""
	if _, err := token.Exchange(context.Background(), cfg, tok); err == nil {
		t.Fatal("no key accepted")
	}
	cfg = e.cfg()
	cfg.Register = nil
	if _, err := token.Exchange(context.Background(), cfg, tok); err == nil {
		t.Fatal("no redactor accepted")
	}
}

func TestExchangeUnreachableIsTyped(t *testing.T) {
	e := newEnv(t)
	tok := e.mint(t, claims(), t0)
	cfg := e.cfg()
	dead := httptest.NewServer(http.NotFoundHandler())
	cfg.IdentityURL = dead.URL
	dead.Close()
	_, err := token.Exchange(context.Background(), cfg, tok)
	if !errors.Is(err, token.ErrUnavailable) {
		t.Fatalf("closed server: %v", err)
	}
	assertClean(t, err, tok, apiKey, dead.URL)

	e.itk.Refuse(503, "UNAVAILABLE", "", "try later")
	if _, err := token.Exchange(context.Background(), e.cfg(), tok); !errors.Is(err, token.ErrUnavailable) {
		t.Fatalf("503: %v", err)
	}
	e.itk.Refuse(429, "RESOURCE_EXHAUSTED", "", "slow down")
	if _, err := token.Exchange(context.Background(), e.cfg(), tok); !errors.Is(err, token.ErrUnavailable) {
		t.Fatalf("429: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.itk.Refuse(0, "", "", "")
	if _, err := token.Exchange(ctx, e.cfg(), tok); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func assertClean(t *testing.T, err error, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(err.Error(), s) {
			t.Fatalf("the error text carries a secret or URL (%d bytes): %v", len(s), err)
		}
	}
}

func TestRefreshKeepsClaims(t *testing.T) {
	e := newEnv(t)
	e.itk.RotateRefresh(true)
	c := claims()
	s, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	before, _ := e.itk.IDTokenClaims(s.Token())
	oldID := s.Token()
	e.setNow(t0.Add(50 * time.Minute))
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Token() == oldID {
		t.Fatal("the ID token did not change")
	}
	after, err := e.itk.IDTokenClaims(s.Token())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"fs", "fr", "fx", "fp", "rb", "user_id"} {
		if before[k] != after[k] {
			t.Errorf("%s changed: %v -> %v", k, before[k], after[k])
		}
	}
	if !s.Expiry().Equal(t0.Add(110 * time.Minute)) {
		t.Fatalf("expiry %v", s.Expiry())
	}
	// The rotated refresh token works for a second refresh.
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.itk.Refreshes() != 2 || e.itk.Exchanges() != 1 {
		t.Fatalf("refreshes %d exchanges %d", e.itk.Refreshes(), e.itk.Exchanges())
	}
}

func TestRefreshOutcomes(t *testing.T) {
	e := newEnv(t)
	c := claims()
	s, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	keep := s.Token()
	e.itk.Refuse(503, "UNAVAILABLE", "", "later")
	if err := s.Refresh(context.Background()); !errors.Is(err, token.ErrUnavailable) {
		t.Fatalf("503: %v", err)
	}
	e.itk.Refuse(0, "", "", "")
	e.itk.DisableUser(c.UID())
	if err := s.Refresh(context.Background()); !errors.Is(err, token.ErrRevoked) {
		t.Fatalf("disabled: %v", err)
	}
	e.itk.DeleteUser(c.UID())
	if err := s.Refresh(context.Background()); !errors.Is(err, token.ErrRevoked) {
		t.Fatalf("deleted: %v", err)
	}
	if s.Token() != keep {
		t.Fatal("a failed refresh replaced the token")
	}
}

// A server that answers with another run's identity must not be adopted.
func TestAnswerForAnotherIdentityRefused(t *testing.T) {
	e := newEnv(t)
	c := claims()
	good, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	// A different user signed in on the same fake provides a foreign ID token.
	other := c
	other.Run = "other-run"
	foreign, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, other, t0))
	if err != nil {
		t.Fatal(err)
	}
	foreignID := foreign.Token()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"idToken": foreignID, "refreshToken": "rt-x-123456", "expiresIn": "3600"})
	}))
	defer srv.Close()
	cfg := e.cfg()
	cfg.IdentityURL = srv.URL
	if _, err := token.Exchange(context.Background(), cfg, e.mint(t, c, t0)); !errors.Is(err, token.ErrTokenMismatch) {
		t.Fatalf("exchange: %v", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id_token": foreignID, "refresh_token": "rt-x-123456", "expires_in": "3600"})
	}))
	defer srv2.Close()
	cfg2 := e.cfg()
	cfg2.SecureTokenURL = srv2.URL
	s, err := token.Exchange(context.Background(), cfg2, e.mint(t, c, t0))
	if err != nil {
		t.Fatal(err)
	}
	keep := s.Token()
	if err := s.Refresh(context.Background()); !errors.Is(err, token.ErrTokenMismatch) {
		t.Fatalf("refresh: %v", err)
	}
	if s.Token() != keep {
		t.Fatal("a foreign ID token was adopted")
	}
	_ = good
}

func TestKeepRefreshesAndRetries(t *testing.T) {
	e := newEnv(t)
	e.itk.SetClock(time.Now)
	e.itk.SetLifetime(2 * time.Second)
	e.setNow(time.Now())
	c := claims()
	c.FX = time.Now().Add(3 * time.Hour)
	var mu sync.Mutex
	var results []error
	cfg := e.cfg()
	cfg.Now = time.Now
	cfg.RefreshBefore = time.Minute // capped to half the 2 s lifetime
	cfg.RetryEvery = 20 * time.Millisecond
	cfg.MinRefreshInterval = 10 * time.Millisecond
	cfg.OnResult = func(op string, err error) { mu.Lock(); results = append(results, err); mu.Unlock() }
	s, err := token.Exchange(context.Background(), cfg, e.mint(t, c, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	first := s.Token()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Keep(ctx) }()
	// The fake counts a refresh before the client swaps the token in, so wait
	// for the token itself.
	waitFor(t, func() bool { return e.itk.Refreshes() >= 1 && s.Token() != first }, "a background refresh that changed the token")
	// An outage: refreshes fail and are retried, then succeed.
	e.itk.Refuse(503, "UNAVAILABLE", "", "later")
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, r := range results {
			if errors.Is(r, token.ErrUnavailable) {
				n++
			}
		}
		return n >= 2
	}, "failed refreshes reported")
	have := e.itk.Refreshes()
	e.itk.Refuse(0, "", "", "")
	waitFor(t, func() bool { return e.itk.Refreshes() > have }, "a refresh after the outage")
	// Revocation ends Keep with the error.
	e.itk.DisableUser(c.UID())
	select {
	case err := <-done:
		if !errors.Is(err, token.ErrRevoked) {
			t.Fatalf("Keep returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Keep did not stop on revocation")
	}
	cancel()
}

func TestKeepStopsOnContext(t *testing.T) {
	e := newEnv(t)
	s, err := token.Exchange(context.Background(), e.cfg(), e.mint(t, claims(), t0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Keep(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Keep ignored its context")
	}
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestFirebaseTokensRedacted(t *testing.T) {
	e := newEnv(t)
	c := claims()
	custom := e.mint(t, c, t0)
	e.itk.RotateRefresh(true)

	// 1. Registered before the first request that carries the token.
	var seen []string
	var regAtRequest []string
	var mu sync.Mutex
	wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		regAtRequest = e.registered()
		mu.Unlock()
		http.Error(w, `{"error":{"code":400,"message":"INVALID_CUSTOM_TOKEN : `+custom+` `+apiKey+`"}}`, 400)
	}))
	defer wrapped.Close()
	cfg := e.cfg()
	cfg.IdentityURL = wrapped.URL
	_, err := token.Exchange(context.Background(), cfg, custom)
	if !errors.Is(err, token.ErrTokenInvalid) {
		t.Fatalf("err = %v", err)
	}
	assertClean(t, err, custom, apiKey, wrapped.URL)
	mu.Lock()
	if !contains(regAtRequest, custom) || !contains(regAtRequest, apiKey) {
		t.Fatal("the custom token and key were not registered before the request")
	}
	mu.Unlock()

	// 2. Every token the real flow produces is registered, and redaction
	// removes them from text.
	s, err := token.Exchange(context.Background(), e.cfg(), custom)
	if err != nil {
		t.Fatal(err)
	}
	e.setNow(t0.Add(40 * time.Minute))
	id1 := s.Token()
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	id2 := s.Token()
	seen = append(seen, custom, apiKey, id1, id2, "rt-1-"+c.UID(), "rt-2-"+c.UID())
	reg := e.registered()
	for _, v := range []string{custom, apiKey, id1, id2} {
		if !contains(reg, v) {
			t.Errorf("a %d-byte secret was never registered", len(v))
		}
	}
	line := "log: " + strings.Join(seen, " | ")
	out := agent.Redact(line, reg)
	for _, v := range seen {
		if strings.Contains(out, v) {
			t.Errorf("a %d-byte secret survives redaction", len(v))
		}
	}

	// 3. The session never prints a token.
	for _, f := range []string{s.String(), (&gcpfakeFmt{s}).all()} {
		for _, v := range seen {
			if strings.Contains(f, v) {
				t.Fatal("formatting the session shows a token")
			}
		}
	}
}

type gcpfakeFmt struct{ s *token.Session }

func (g *gcpfakeFmt) all() string {
	return strings.Join([]string{sprint("%v", g.s), sprint("%+v", g.s), sprint("%#v", g.s)}, " ")
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// TestMintCarriesRepoClaim: an issuer that validated a canonical repository
// signs it into the run's identity as frp (D3740), under the wire name the
// credentials service reads back, and it is the claim key and no other.
func TestMintCarriesRepoClaim(t *testing.T) {
	e := newEnv(t)
	c := claims()
	c.Repo = "github/acme/app"
	cl := payload(t, e.mint(t, c, t0))["claims"].(map[string]any)
	if cl[token.ClaimRepo] != c.Repo {
		t.Errorf("claim %s = %v, want %q", token.ClaimRepo, cl[token.ClaimRepo], c.Repo)
	}
	if token.ClaimRepo != "frp" {
		t.Errorf("ClaimRepo = %q, want frp", token.ClaimRepo)
	}
}

// TestClaimsSizeCountsTheRepoClaim: the signed name is measured with the rest
// of the set (F6), so a launch whose claim set would exceed Firebase's bound is
// refused where a person can still drop something. A claim set with no name is
// the one every earlier release measured.
func TestClaimsSizeCountsTheRepoClaim(t *testing.T) {
	c := claims()
	base := token.ClaimsSize(c)
	c.Repo = "github/acme/app"
	with := token.ClaimsSize(c)
	if with <= base {
		t.Fatalf("ClaimsSize = %d with the repo claim and %d without", with, base)
	}
	// The added key is the only difference, and json.Marshal sorts a map's keys:
	// frp sits between fr and fs, so the growth is exactly the key and its value.
	if want := base + len(`,"frp":"github/acme/app"`); with != want {
		t.Fatalf("ClaimsSize = %d, want %d (base %d plus the repo claim)", with, want, base)
	}
}
