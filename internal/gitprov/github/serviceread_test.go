package github

// The GitHub read mint's client half: the call it makes, the identity it
// presents, the App ID it names, the repository it checks, and the one rule
// every refusal here keeps -- no value reaches an error.
//
// The fixtures are built at run time. No literal in this file is, or looks
// like, a credential.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeReadService stands in for the credentials service's GitHub read mint. It
// records what it was asked and answers what the case set.
type fakeReadService struct {
	srv *httptest.Server

	token   string
	expires time.Duration
	// now is the clock the answer's expiry is built from, so a test that moves
	// its own clock forward moves the token's life with it.
	now       func() time.Time
	names     string // the repository the answer names; "" means the one asked for
	status    int
	body      string // a raw answer body, when a case needs one
	lastBody  string
	lastAuth  string
	lastPath  string
	callCount int
}

func newReadService(t *testing.T) *fakeReadService {
	t.Helper()
	f := &fakeReadService{
		token:   "fake-" + t.Name() + "-service-token-not-a-real-credential",
		expires: 2 * time.Hour,
		now:     time.Now,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.lastBody = string(body)
		f.lastAuth = r.Header.Get("Authorization")
		f.lastPath = r.URL.Path
		f.callCount++
		if f.body != "" {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(f.body))
			return
		}
		if f.status != 0 && f.status != http.StatusOK {
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":"state_unavailable","message":"refused"}`))
			return
		}
		var req struct {
			Repository string `json:"repository"`
		}
		_ = json.Unmarshal(body, &req)
		name := req.Repository
		if f.names != "" {
			name = f.names
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      f.token,
			"expires_at": f.now().Add(f.expires).UTC().Format(time.RFC3339Nano),
			"repository": name,
		})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// tokens is the client under test, pointed at the fake with a made-up identity
// and App ID.
func (f *fakeReadService) tokens(repo string) *ServiceReadTokens {
	return &ServiceReadTokens{
		URL:        f.srv.URL,
		Repository: repo,
		AppID:      testReadAppID,
		IDToken:    func(context.Context) (string, error) { return "fake-identity-token-not-a-real-credential", nil },
		HTTP:       f.srv.Client(),
	}
}

const (
	testReadRepo      = "acme/aurora"
	testReadAppID     = "1234"
	testReadElsewhere = "acme/elsewhere"
)

func TestServiceReadTokens(t *testing.T) {
	f := newReadService(t)
	s := f.tokens(testReadRepo)
	// The clock is the test's, so "the cached token is still good" and "the
	// cached token has run down" are two instants a test can stand at without
	// waiting two hours for one of them.
	at := time.Now()
	s.Now = func() time.Time { return at }
	f.now = func() time.Time { return at }

	tok, exp, err := s.Token(context.Background(), 2*time.Minute)
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if tok != f.token || exp.IsZero() {
		t.Fatalf("Token = %q, %s, want the service's own token and life", tok, exp)
	}
	if f.lastPath != ServiceReadPath {
		t.Errorf("the call went to %s, want %s", f.lastPath, ServiceReadPath)
	}
	if !strings.HasPrefix(f.lastAuth, "Bearer ") {
		t.Errorf("the call presented no bearer identity: %q", f.lastAuth)
	}
	// The service hears the repository the caller is reading, in the spelling
	// the installation uses, and the App ID the mint is signed as -- and
	// nothing else: there is no permission field, no root and no second
	// repository for a caller to widen the mint with.
	if want := `{"repository":"` + testReadRepo + `","app_id":"` + testReadAppID + `"}`; f.lastBody != want {
		t.Errorf("the call's body = %s, want %s", f.lastBody, want)
	}

	// A second call under the same validity is served from the cache: a mint is
	// an audited act, so one read is one mint.
	if _, _, err := s.Token(context.Background(), 2*time.Minute); err != nil {
		t.Fatalf("the cached Token: %v", err)
	}
	if f.callCount != 1 {
		t.Errorf("the service was called %d times for two reads under one validity, want one", f.callCount)
	}
	// And a cached token that can no longer satisfy the asked validity mints
	// again, rather than handing the provider something that dies under it.
	at = at.Add(110 * time.Minute)
	if _, _, err := s.Token(context.Background(), 30*time.Minute); err != nil {
		t.Fatalf("the minting Token: %v", err)
	}
	if f.callCount != 2 {
		t.Errorf("the service was called %d times, want two: a token that cannot satisfy the asked validity is minted again", f.callCount)
	}

	t.Run("an answer naming another repository is refused", func(t *testing.T) {
		other := newReadService(t)
		other.names = testReadElsewhere
		if _, _, err := other.tokens(testReadRepo).Token(context.Background(), 2*time.Minute); err == nil {
			t.Fatal("a token the service minted for another repository was used")
		}
	})

	t.Run("an answer with no token is refused", func(t *testing.T) {
		bare := newReadService(t)
		bare.body = `{"expires_at":"2099-01-01T00:00:00Z","repository":"` + testReadRepo + `"}`
		bare.status = http.StatusOK
		if _, _, err := bare.tokens(testReadRepo).Token(context.Background(), 2*time.Minute); err == nil {
			t.Fatal("an answer carrying no token was accepted")
		}
	})

	t.Run("a mint with nothing to present is refused without a call", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			s    *ServiceReadTokens
		}{
			{"no service URL", &ServiceReadTokens{Repository: testReadRepo, AppID: testReadAppID, IDToken: func(context.Context) (string, error) { return "x", nil }}},
			{"no repository", &ServiceReadTokens{URL: f.srv.URL, AppID: testReadAppID, IDToken: func(context.Context) (string, error) { return "x", nil }}},
			// An empty App ID is deliberately NOT one of these: a call that
			// names none is minted as the one the service records for the
			// repository (D3813, TestServiceReadTokensNamesNoAppID).
			{"no identity", &ServiceReadTokens{URL: f.srv.URL, Repository: testReadRepo, AppID: testReadAppID}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := f.callCount
				if _, _, err := tc.s.Token(context.Background(), time.Minute); err == nil {
					t.Fatal("a read mint with nothing to present was made")
				}
				if f.callCount != before {
					t.Error("the service was called anyway")
				}
			})
		}
	})

	t.Run("the service URL must be one an identity token may be sent to", func(t *testing.T) {
		for _, raw := range []string{"http://creds.example.invalid", "https://user@creds.example.invalid", "https://creds.example.invalid/v1", "creds.example.invalid"} {
			s := f.tokens(testReadRepo)
			s.URL = raw
			if _, _, err := s.Token(context.Background(), time.Minute); err == nil {
				t.Errorf("a read mint was sent to %q, and it carries the caller's own identity", raw)
			}
		}
	})

	t.Run("a redirect is not followed", func(t *testing.T) {
		landed := 0
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			landed++
		}))
		defer elsewhere.Close()
		redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+ServiceReadPath, http.StatusTemporaryRedirect)
		}))
		defer redirect.Close()
		s := f.tokens(testReadRepo)
		s.URL = redirect.URL
		s.HTTP = redirect.Client()
		if _, _, err := s.Token(context.Background(), time.Minute); err == nil {
			t.Fatal("a redirected read mint was followed")
		}
		if landed != 0 {
			t.Fatalf("the caller's own identity token was replayed to the redirect's target %d times", landed)
		}
	})
}

// TestServiceReadTokensRepoIsAFreshCacheForOneRepository: a token minted for one
// repository must never be handed to a read of another, and the App ID travels
// with the repository. Repo is the only way to build one, so a caller cannot
// leave either empty and get a mint whose answer could not be checked.
func TestServiceReadTokensRepoIsAFreshCacheForOneRepository(t *testing.T) {
	f := newReadService(t)
	base := f.tokens(testReadRepo)
	first := base.Repo(testReadRepo, testReadAppID)
	second := base.Repo(testReadElsewhere, testReadAppID)
	if _, _, err := first.Token(context.Background(), time.Minute); err != nil {
		t.Fatalf("Token: %v", err)
	}
	if f.callCount != 1 {
		t.Fatalf("the service was called %d times, want one", f.callCount)
	}
	// The second repository is its own cache: it mints its own token, and the
	// call names the repository and the App ID this client was built with.
	if _, _, err := second.Token(context.Background(), time.Minute); err != nil {
		t.Fatalf("the second repository's Token: %v", err)
	}
	if f.callCount != 2 {
		t.Errorf("the service was called %d times for two repositories, want two", f.callCount)
	}
	if want := `{"repository":"` + testReadElsewhere + `","app_id":"` + testReadAppID + `"}`; f.lastBody != want {
		t.Errorf("the second call's body = %s, want %s", f.lastBody, want)
	}
}

// TestServiceReadTokensAsksAgainWithTheSecondIdentity: a credentials service
// deployed before the person's ADC audience existed answers the ADC-minted token
// with its identity refusal (403), and Cloud Run's IAM front door answers a
// token whose audience it does not recognise with 401 before the service sees
// it. Either way the read is asked again with the alternate identity -- the
// person's gcloud token -- so an installation one release behind serves the read
// instead of stranding the person. A service that means its refusal still
// refuses, after that one ask, and a client with no second identity asks once
// and keeps the refusal.
func TestServiceReadTokensAsksAgainWithTheSecondIdentity(t *testing.T) {
	cases := []struct {
		name   string
		status int    // the status the first identity earns
		admits string // the identity the service admits; "" means it admits none
		want   string
	}{
		{name: "the service one release behind", status: http.StatusForbidden, admits: "the-gcloud-token", want: "the-read-token"},
		{name: "the front door refuses the ADC token", status: http.StatusUnauthorized, admits: "the-gcloud-token", want: "the-read-token"},
		{name: "a service that means its refusal", status: http.StatusForbidden, admits: "", want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				asked = append(asked, id)
				if id != c.admits {
					w.WriteHeader(c.status)
					_, _ = w.Write([]byte(`{"error":"caller_not_admitted","message":"refused"}`))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token":      "the-read-token",
					"expires_at": time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339Nano),
					"repository": testReadRepo,
				})
			}))
			defer srv.Close()
			// The two identities are the caller's token minted two ways, as
			// internal/cli's person mint answers them; they need not be the same
			// account.
			s := &ServiceReadTokens{
				URL:              srv.URL,
				Repository:       testReadRepo,
				AppID:            testReadAppID,
				IDToken:          func(context.Context) (string, error) { return "the-adc-token", nil },
				AlternateIDToken: func(context.Context) (string, error) { return "the-gcloud-token", nil },
				HTTP:             srv.Client(),
			}
			tok, _, err := s.Token(context.Background(), time.Minute)
			if c.want == "" {
				if err == nil {
					t.Fatal("a service that refused both identities returned no error")
				}
				if !strings.Contains(err.Error(), "caller_not_admitted") {
					t.Errorf("the refusal does not name the service's error code: %v", err)
				}
			} else {
				if err != nil {
					t.Fatalf("Token: %v", err)
				}
				if tok != c.want {
					t.Errorf("Token = %q, want %q", tok, c.want)
				}
			}
			if want := []string{"the-adc-token", "the-gcloud-token"}; len(asked) != 2 || asked[0] != want[0] || asked[1] != want[1] {
				t.Errorf("the service was asked with %q, want exactly the two identities %q", asked, want)
			}
		})
	}
}

// TestServiceReadTokensKeepsTheRefusalWithNoSecondIdentity: a client that can
// mint the caller's token one way has nothing else to present, so the service
// is asked once and its own refusal is the answer.
func TestServiceReadTokensKeepsTheRefusalWithNoSecondIdentity(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"caller_not_admitted","message":"refused"}`))
	}))
	defer srv.Close()
	s := &ServiceReadTokens{
		URL:        srv.URL,
		Repository: testReadRepo,
		AppID:      testReadAppID,
		IDToken:    func(context.Context) (string, error) { return "the-only-token", nil },
		HTTP:       srv.Client(),
	}
	if _, _, err := s.Token(context.Background(), time.Minute); err == nil || !strings.Contains(err.Error(), "caller_not_admitted") {
		t.Fatalf("Token = %v, want the service's own refusal", err)
	}
	if want := []string{"the-only-token"}; len(asked) != 1 || asked[0] != want[0] {
		t.Errorf("the service was asked with %q, want exactly %q", asked, want)
	}
}

// TestServiceReadTokensNamesNoAppID: a client that holds no App ID of its own
// for the repository names none — the field is OMITTED from the body rather
// than sent empty — and the service signs as the App ID its own record holds
// (D3813). It is what makes a read work on a machine with no configuration for
// the repository.
func TestServiceReadTokensNamesNoAppID(t *testing.T) {
	f := newReadService(t)
	s := f.tokens(testReadRepo)
	s.AppID = ""
	if _, _, err := s.Token(context.Background(), time.Minute); err != nil {
		t.Fatalf("a read mint naming no App ID was refused by a service that records one: %v", err)
	}
	if strings.Contains(f.lastBody, `"app_id"`) {
		t.Errorf("the read mint's body carries an app_id field a caller named none for: %s", f.lastBody)
	}
	if !strings.Contains(f.lastBody, `"repository":"`+testReadRepo+`"`) {
		t.Errorf("the read mint's body does not name the repository: %s", f.lastBody)
	}
}

// TestServiceReadTokensPrintsTheRefusalClass: the service's class and the
// status the upstream answered with reach the command's own error, which is
// what tells a project whose recorded App ID GitHub refuses from a service
// that cannot read its bundle (D3813).
//
// The two fields are read and the sentence beside them is not: a command's
// output relays nothing another writer wrote, and the words it does carry are
// held to the shape this contract writes.
func TestServiceReadTokensPrintsTheRefusalClass(t *testing.T) {
	const sentence = "credsvc: GitHub did not mint an installation token, and this sentence is the operator's"
	f := newReadService(t)
	f.status = http.StatusServiceUnavailable
	f.body = `{"error":"state_unavailable","class":"upstream","upstream_status":401,"message":"` + sentence + `"}`

	_, _, err := f.tokens(testReadRepo).Token(context.Background(), time.Minute)
	if err == nil {
		t.Fatal("a refused read mint returned no error")
	}
	for _, want := range []string{"state_unavailable", "upstream", "401"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not carry %q, which is what a caller has to act on: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), sentence) {
		t.Errorf("the refusal relays the service's own sentence: %v", err)
	}
}

// TestServiceReadTokensDropsAClassItDidNotWrite: the class and the status are
// another writer's, so a word outside the contract's shape and a number no host
// could answer with are dropped with the rest of a body this code did not
// write — a command prints the service's code and nothing an answer invented.
func TestServiceReadTokensDropsAClassItDidNotWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		absent []string
	}{
		{
			name:   "a class that is not a word",
			body:   `{"error":"state_unavailable","class":"upstream (401)","upstream_status":401}`,
			absent: []string{"upstream", "401"},
		},
		{
			// The class is the contract's own word and stays; the number is one
			// no host answered with and goes, so a command is never told a
			// status nobody sent.
			name:   "a status no host answered",
			body:   `{"error":"state_unavailable","class":"upstream","upstream_status":9999}`,
			absent: []string{"answered 9999", "9999"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReadService(t)
			f.status = http.StatusServiceUnavailable
			f.body = tc.body
			_, _, err := f.tokens(testReadRepo).Token(context.Background(), time.Minute)
			if err == nil {
				t.Fatal("a refused read mint returned no error")
			}
			if !strings.Contains(err.Error(), "state_unavailable") {
				t.Errorf("the refusal does not name the service's code: %v", err)
			}
			for _, absent := range tc.absent {
				if strings.Contains(err.Error(), absent) {
					t.Errorf("the refusal relays %q, which this contract did not write: %v", absent, err)
				}
			}
		})
	}
}

// TestServiceReadTokensRedacted: the service's answer is another writer's bytes,
// and a refusal of it must carry none of them. The endpoint here is the case
// that makes that concrete -- it prints the token back in the message beside the
// error code, which is what an over-helpful (or hostile) answer looks like.
func TestServiceReadTokensRedacted(t *testing.T) {
	f := newReadService(t)
	f.status = http.StatusServiceUnavailable
	f.body = fmt.Sprintf(`{"error":"state_unavailable","message":"the service minted %s and would not hand it over"}`, f.token)

	_, _, err := f.tokens(testReadRepo).Token(context.Background(), time.Minute)
	if err == nil {
		t.Fatal("a refused read mint returned no error")
	}
	if strings.Contains(err.Error(), f.token) {
		t.Fatalf("the refusal carries a token: %v", err)
	}
	// The code IS relayed, because an operator needs to tell one refusal from
	// another, and it is this contract's own bounded word.
	if !strings.Contains(err.Error(), "state_unavailable") {
		t.Errorf("the refusal does not name the service's error code: %v", err)
	}
}
