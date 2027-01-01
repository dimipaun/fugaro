package personsession

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
)

const (
	testEndpoint = "https://fugaro-mobile-abc-uc.a.run.app"
	testProject  = "acme-prod"
	testDoor     = "https://fugaro-credentials-abc-uc.a.run.app"
	testEmail    = "ana@example.com"
	testSub      = "100200300"
)

// service is the public service and Identity Toolkit: it rotates as the phone's
// store does, so a token older than the previous one ends the session.
type service struct {
	t   *testing.T
	mu  sync.Mutex
	now time.Time

	key             ed25519.PublicKey
	current, before int
	ended           bool
	refreshes       int
	exchanges       int
	logouts         int
	role            access.Role
	// lose drops the next refresh's answer after the service has rotated.
	lose bool
	// onRefresh runs inside a refresh.
	onRefresh func()
	refuse    computersession.Code
	status    int
	// down is how many refreshes answer 503 first.
	down int
}

func rt(n int) string { return fmt.Sprintf("refresh-%d", n) }

func (s *service) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	answer := func(status int, v any) (*http.Response, error) {
		data, _ := json.Marshal(v)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(data))), Request: r}, nil
	}
	refuse := func(c computersession.Code) (*http.Response, error) {
		return answer(http.StatusForbidden, computersession.Error{Code: c, Message: "refused"})
	}
	signed := func(purpose, token, sig string) bool {
		raw, err := base64.RawURLEncoding.DecodeString(sig)
		return err == nil && ed25519.Verify(s.key, computersession.SignatureMessage(purpose, token), raw)
	}
	switch r.URL.Host + r.URL.Path {
	case "identitytoolkit.googleapis.com/v1/accounts:signInWithCustomToken":
		s.exchanges++
		if r.URL.Query().Get("key") != "web-key" {
			s.t.Errorf("exchanged with key %q", r.URL.Query().Get("key"))
		}
		return answer(200, map[string]string{"idToken": fmt.Sprintf("person-%d", s.exchanges), "refreshToken": "firebase-refresh", "expiresIn": "3600"})
	case strings.TrimPrefix(testEndpoint, "https://") + computersession.RouteChallenge:
		return answer(200, computersession.ChallengeResponse{Challenge: "challenge-1"})
	case strings.TrimPrefix(testEndpoint, "https://") + computersession.RouteLogin:
		var in computersession.LoginRequest
		_ = json.Unmarshal(body, &in)
		s.key, _ = base64.RawURLEncoding.DecodeString(in.DevicePublicKey)
		s.current, s.before, s.ended = s.current+10, 0, false
		return answer(200, computersession.LoginResponse{Tokens: s.tokens(), ProjectID: "acme", GCPProject: testProject, APIKey: "web-key"})
	case strings.TrimPrefix(testEndpoint, "https://") + computersession.RouteRefresh:
		if s.onRefresh != nil {
			s.onRefresh()
		}
		var in computersession.RefreshRequest
		_ = json.Unmarshal(body, &in)
		if s.status != 0 {
			return answer(s.status, computersession.Error{Code: s.refuse, Message: "refused"})
		}
		if s.down > 0 {
			s.down--
			return answer(503, computersession.Error{Message: "ask an admin to run fugaro update"})
		}
		if s.refuse != "" {
			return refuse(s.refuse)
		}
		if s.ended || !signed(computersession.PurposeRefresh, in.RefreshToken, in.Signature) {
			return refuse(computersession.CodeSignInAgain)
		}
		s.refreshes++
		switch in.RefreshToken {
		case rt(s.current):
			s.before, s.current = s.current, s.current+1
		case rt(s.before):
		default:
			s.ended = true
			return refuse(computersession.CodeSignInAgain)
		}
		if s.lose {
			s.lose = false
			return nil, errors.New("connection reset")
		}
		return answer(200, s.tokens())
	case strings.TrimPrefix(testEndpoint, "https://") + computersession.RouteLogout:
		var in computersession.LogoutRequest
		_ = json.Unmarshal(body, &in)
		s.logouts++
		if s.status != 0 {
			return answer(s.status, computersession.Error{})
		}
		s.ended = true
		return answer(200, computersession.LogoutResponse{})
	}
	s.t.Errorf("an unexpected call to %s", r.URL)
	return answer(404, nil)
}

func (s *service) tokens() computersession.Tokens {
	return computersession.Tokens{
		RefreshToken: rt(s.current), Role: s.role, Email: testEmail, Sub: testSub,
		AccessToken: fmt.Sprintf("ya29.access-%d", s.current), ExpiresAt: s.now.Add(computersession.AccessTokenLifetime),
		FrontDoor: map[string]string{testDoor: jwt(s.current, s.now.Add(time.Hour))}, CustomToken: "custom",
	}
}

func jwt(n int, exp time.Time) string {
	body, _ := json.Marshal(map[string]any{"n": n, "exp": exp.Unix()})
	return "h." + base64.RawURLEncoding.EncodeToString(body) + ".s"
}

func (s *service) set(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// signedIn is a computer just signed in, with its clock, keychain and service.
func signedIn(t *testing.T) (*service, *keychain.Fake) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("LocalAppData", home)
	svc := &service{t: t, now: time.Unix(1_800_000_000, 0), role: access.RoleOperator}
	store := &keychain.Fake{}
	oldStore, oldTransport, oldNow, oldRetry := Keychain, Transport, now, retryAfter
	t.Cleanup(func() { Keychain, Transport, now, retryAfter = oldStore, oldTransport, oldNow, oldRetry })
	retryAfter = 0
	Keychain = func() keychain.Store { return store }
	Transport = svc
	now = func() time.Time { svc.mu.Lock(); defer svc.mu.Unlock(); return svc.now }
	signIn(t)
	return svc, store
}

func signIn(t *testing.T) {
	t.Helper()
	login, err := Begin(t.Context(), testEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	if want := computersession.Binding("challenge-1", login.publicKey()); login.Binding() != want {
		t.Errorf("the binding is %q, want %q", login.Binding(), want)
	}
	answer, err := login.Finish(t.Context(), "assertion", "nonce", "", "laptop")
	if err != nil {
		t.Fatal(err)
	}
	if err := login.Store(t.Context(), answer); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T) *Session {
	t.Helper()
	s, ok, err := Open(t.Context(), testProject)
	if err != nil || !ok {
		t.Fatalf("Open = %v, %v", ok, err)
	}
	return s
}

func (s *service) pass(d time.Duration) { s.set(func() { s.now = s.now.Add(d) }) }

func TestASignedInComputerAnswersEveryToken(t *testing.T) {
	svc, store := signedIn(t)
	s := open(t)
	if tok, err := s.TokenSource(t.Context()).Token(); err != nil || tok.AccessToken != "ya29.access-10" {
		t.Errorf("access = %v, %v", tok, err)
	}
	if tok, err := s.FrontDoorToken(t.Context(), testDoor+"/"); err != nil || !strings.HasPrefix(tok, "h.") {
		t.Errorf("front door = %q, %v", tok, err)
	}
	if svc.refreshes != 0 {
		t.Errorf("%d refreshes for tokens the sign-in had just given", svc.refreshes)
	}
	person, err := s.PersonToken(t.Context())
	if err != nil || person != "person-1" {
		t.Errorf("person = %q, %v", person, err)
	}
	// The next command finds all three in the keychain.
	next := open(t)
	if again, err := next.PersonToken(t.Context()); err != nil || again != person || svc.refreshes != 1 {
		t.Errorf("the next command's = %q, %v after %d refreshes", again, err, svc.refreshes)
	}
	if email, sub := next.Person(); email != testEmail || sub != testSub || next.Role() != access.RoleOperator {
		t.Errorf("the person is %s, %s, %s", email, sub, next.Role())
	}
	for name, v := range store.Keys {
		doc, err := base64.RawURLEncoding.DecodeString(v)
		if err != nil || len(v) > itemMax {
			t.Errorf("%s holds a value macOS or Windows would refuse", name)
		}
		if strings.Contains(string(doc), "firebase-refresh") {
			t.Errorf("%s keeps Firebase's refresh token", name)
		}
	}
	if _, err := s.FrontDoorToken(t.Context(), "https://other.example"); err == nil {
		t.Error("a service nobody lent a token for was opened")
	}
}

func TestTwoProcessesRefreshOnce(t *testing.T) {
	svc, _ := signedIn(t)
	svc.pass(9 * time.Minute)
	// Each opened session is a process: they share the keychain and the lock file.
	const processes = 8
	var wg sync.WaitGroup
	for range processes {
		s := open(t)
		wg.Go(func() {
			if tok, err := s.TokenSource(t.Context()).Token(); err != nil || tok.AccessToken != "ya29.access-11" {
				t.Errorf("Token = %v, %v", tok, err)
			}
		})
	}
	wg.Wait()
	if svc.refreshes != 1 || svc.ended {
		t.Errorf("%d refreshes, ended %v", svc.refreshes, svc.ended)
	}
}

func TestRefreshLostAnswerIsRetried(t *testing.T) {
	svc, _ := signedIn(t)
	svc.pass(9 * time.Minute)
	svc.set(func() { svc.lose = true })
	s := open(t)
	if _, err := s.TokenSource(t.Context()).Token(); err == nil || errors.Is(err, ErrSignInAgain) {
		t.Fatalf("a lost answer: %v", err)
	}
	for _, s := range []*Session{s, open(t)} {
		if tok, err := s.TokenSource(t.Context()).Token(); err != nil || tok.AccessToken != "ya29.access-11" {
			t.Errorf("the retry = %v, %v", tok, err)
		}
	}
}

func TestAServiceDownIsAskedOnceMoreAndKeepsTheSession(t *testing.T) {
	svc, _ := signedIn(t)
	svc.pass(9 * time.Minute)
	s := open(t)
	svc.set(func() { svc.down = 2 })
	if _, err := s.TokenSource(t.Context()).Token(); err == nil || errors.Is(err, ErrSignInAgain) || !strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("a service down twice: %v", err)
	}
	svc.set(func() { svc.down = 1 })
	if _, err := s.TokenSource(t.Context()).Token(); err != nil {
		t.Errorf("a service down once: %v", err)
	}
}

func TestTheSuccessorIsStoredBeforeAnythingIsUsed(t *testing.T) {
	svc, store := signedIn(t)
	svc.pass(9 * time.Minute)
	s := open(t)
	svc.set(func() { svc.onRefresh = func() { store.Backend = keychain.ErrBackend } })
	if tok, err := s.TokenSource(t.Context()).Token(); err == nil {
		t.Errorf("a token whose successor was not stored was used: %v", tok)
	}
	if svc.exchanges != 0 {
		t.Error("the custom token was spent before the successor was stored")
	}
	svc.set(func() { svc.onRefresh = nil })
	store.Backend = nil
	if _, err := s.TokenSource(t.Context()).Token(); err != nil {
		t.Errorf("the retry: %v", err)
	}
}

func TestACancelledCommandStillStoresTheSuccessor(t *testing.T) {
	svc, store := signedIn(t)
	Keychain = func() keychain.Store { return ctxStore{store} }
	svc.pass(9 * time.Minute)
	s := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	tokens := func() computersession.Tokens {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		svc.current++
		return svc.tokens()
	}()
	cancel()
	if err := s.adopt(ctx, tokens); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := readRecord(t.Context(), store, testProject); !ok || err != nil || rec.RefreshToken != tokens.RefreshToken {
		t.Errorf("stored %v, %v", ok, err)
	}
}

// ctxStore refuses an ended context, as a real keychain program does.
type ctxStore struct{ keychain.Store }

func (s ctxStore) Put(ctx context.Context, item keychain.Item, key keychain.Key) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.Store.Put(ctx, item, key)
}

func TestExpiredTokenRenewsAfterSleep(t *testing.T) {
	svc, _ := signedIn(t)
	source := open(t).TokenSource(t.Context())
	first, err := source.Token()
	if err != nil {
		t.Fatal(err)
	}
	svc.pass(8 * time.Hour)
	second, err := source.Token()
	if err != nil || second.AccessToken == first.AccessToken || !second.Expiry.After(svc.now) {
		t.Errorf("after a sleep: %v, %v", second, err)
	}
}

func TestSessionOverSaysSignInAgain(t *testing.T) {
	for _, code := range []computersession.Code{computersession.CodeSignInAgain, computersession.CodeNotAMember, computersession.CodeRepoRoleOnly} {
		svc, _ := signedIn(t)
		s := open(t)
		svc.pass(time.Hour)
		svc.set(func() { svc.refuse = code })
		if _, err := s.PersonToken(t.Context()); !errors.Is(err, ErrSignInAgain) {
			t.Errorf("%s: %v", code, err)
		}
		// A service that fails says nothing about the person.
		svc.set(func() { svc.status = 503 })
		if _, err := s.PersonToken(t.Context()); err == nil || errors.Is(err, ErrSignInAgain) {
			t.Errorf("%s in a 503: %v", code, err)
		}
	}
	svc, _ := signedIn(t)
	s := open(t)
	if had, told, err := Logout(t.Context(), testProject); !had || told != nil || err != nil {
		t.Fatalf("Logout = %v, %v, %v", had, told, err)
	}
	svc.pass(time.Hour)
	if _, err := s.TokenSource(t.Context()).Token(); !errors.Is(err, ErrSignInAgain) || !strings.Contains(err.Error(), "fugaro login") {
		t.Errorf("after a logout elsewhere: %v", err)
	}
}

func TestEveryRefusalIsOneShortLine(t *testing.T) {
	for _, c := range append(computersession.Codes(), "unheard_of") {
		msg := (&Refusal{Code: c, Message: "why\nnot"}).Error()
		if len(msg) > 140 || strings.Contains(msg, "\n") || strings.HasPrefix(msg, "the sign-in service refused") != (c == "unheard_of") {
			t.Errorf("%s: %q", c, msg)
		}
	}
}

func TestNoTokenReachesAnError(t *testing.T) {
	svc, store := signedIn(t)
	secrets := []string{"refresh-", "ya29.", "custom", "person-", "web-key"}
	check := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s did not fail", what)
			return
		}
		for _, s := range secrets {
			if strings.Contains(err.Error(), s) {
				t.Errorf("%s: %v", what, err)
			}
		}
	}
	s := open(t)
	svc.pass(time.Hour)
	svc.set(func() { svc.lose = true })
	_, err := s.PersonToken(t.Context())
	check("a lost answer", err)
	svc.set(func() { svc.status = 500 })
	_, err = s.PersonToken(t.Context())
	check("a 500", err)
	svc.set(func() { svc.status = 0 })
	Transport = refuseIdentity{svc}
	_, err = s.PersonToken(t.Context())
	check("an unreachable Firebase", err)
	Transport = svc
	svc.pass(time.Hour)
	svc.set(func() { svc.onRefresh = func() { store.Backend = keychain.ErrBackend } })
	_, err = s.PersonToken(t.Context())
	check("a broken keychain", err)

	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(cache + "/fugaro/sessions")
	if err != nil || len(files) != 1 {
		t.Fatalf("the lock files are %v, %v", files, err)
	}
	if info, err := files[0].Info(); err != nil || info.Size() != 0 {
		t.Errorf("the lock file holds %d bytes, %v", info.Size(), err)
	}
}

type refuseIdentity struct{ *service }

func (r refuseIdentity) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "identitytoolkit.googleapis.com" {
		return nil, errors.New("no route")
	}
	return r.service.RoundTrip(req)
}

func TestSigningInAgainReplacesTheSession(t *testing.T) {
	svc, store := signedIn(t)
	old := open(t)
	if _, err := old.PersonToken(t.Context()); err != nil {
		t.Fatal(err)
	}
	signIn(t)
	if svc.logouts != 1 {
		t.Errorf("the replaced session was ended %d times", svc.logouts)
	}
	svc.set(func() { svc.ended = false })
	svc.pass(time.Hour)
	// A command that began under the old one goes on under the new one.
	if _, err := old.PersonToken(t.Context()); err != nil {
		t.Error(err)
	}
	if _, _, err := Logout(t.Context(), testProject); err != nil || len(store.Keys) != 0 {
		t.Errorf("a logout left %v, %v", store.Keys, err)
	}
}

func TestStoreRefusesAnotherServiceForTheSameProject(t *testing.T) {
	_, store := signedIn(t)
	before := store.Keys["fugaro-"+testProject+"-session"]
	login := &Login{endpoint: "https://elsewhere.example", key: ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}
	err := login.Store(t.Context(), computersession.LoginResponse{GCPProject: testProject})
	if err == nil || store.Keys["fugaro-"+testProject+"-session"] != before {
		t.Errorf("another service took the session: %v", err)
	}
}

func TestLogoutWithTheServiceDownStillSignsOutHere(t *testing.T) {
	svc, store := signedIn(t)
	svc.set(func() { svc.status = 503 })
	had, told, err := Logout(t.Context(), testProject)
	if !had || told == nil || err != nil || len(store.Keys) != 0 {
		t.Errorf("Logout = %v, %v, %v, leaving %v", had, told, err, store.Keys)
	}
	if had, told, err := Logout(t.Context(), testProject); had || told != nil || err != nil {
		t.Errorf("a second Logout = %v, %v, %v", had, told, err)
	}
}

func TestTheLongestProjectHasItemNames(t *testing.T) {
	for _, kind := range []string{kindSession, kindAccess, kindPerson, kindDoor(testDoor)} {
		if _, err := itemFor(strings.Repeat("p", 30), kind); err != nil {
			t.Error(err)
		}
	}
}

func TestAWaitForTheLockEndsWithItsContext(t *testing.T) {
	signedIn(t)
	release, err := lockProject(t.Context(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := lockProject(ctx, testProject); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a held lock: %v", err)
	}
	old := lockWait
	t.Cleanup(func() { lockWait = old })
	lockWait = 20 * time.Millisecond
	if _, err := lockProject(t.Context(), testProject); err == nil || !strings.Contains(err.Error(), "another fugaro command") {
		t.Errorf("a lock nobody gives back: %v", err)
	}
	lockWait = old
	release()
	again, err := lockProject(t.Context(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

// stuckStore answers nothing until its context ends, as a keyring that waits on a
// desktop prompt does.
type stuckStore struct{ keychain.Store }

func (stuckStore) Key(ctx context.Context, _ keychain.Item) (keychain.Key, error) {
	<-ctx.Done()
	return keychain.Key{}, ctx.Err()
}

func (stuckStore) Delete(ctx context.Context, _ keychain.Item) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestAStuckKeychainIsGivenUpOn(t *testing.T) {
	old := keychainTimeout
	t.Cleanup(func() { keychainTimeout = old })
	keychainTimeout = time.Millisecond
	if _, _, err := readRecord(t.Context(), stuckStore{}, testProject); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a read: %v", err)
	}
	if err := remove(t.Context(), stuckStore{}, testProject, kindSession); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a delete: %v", err)
	}
}
