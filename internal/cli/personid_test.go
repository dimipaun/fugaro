package cli

//fugaro:labels personid

// A person's own Google ID token (A3, D902, personid.go): the document the mint
// reads, the exchange it makes, the argv the gcloud fallback is run with, and
// the refusals a machine that can mint one neither way gets.
//
// Every test here replaces the seams the mint is run through — the ADC document
// (personADCDocument), the token endpoint (personADCTokenURL, pointed at a
// server of the test's own) and gcloud's own two process seams — so no test
// reads the machine it runs on and none mints a real credential. The machine's
// own ADC cannot be read by accident: TestMain points
// GOOGLE_APPLICATION_CREDENTIALS at a path that does not exist (main_test.go).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcloudexec"
)

// personGcloudStub replaces the mint's two process seams for one test: what
// `gcloud config list` answers, whether the binary is on PATH, and what
// `gcloud auth print-identity-token` answers. It records the argv of every
// call, because the argv IS the subject: which flags a user account, a service
// account and an impersonated account each take is the whole of
// personIdentityArgs.
type personGcloudStub struct {
	lookPathErr error
	configOut   string
	configErr   error
	tokenOut    string
	tokenErr    error
	mu          sync.Mutex // doctor mints from several checks at once
	args        [][]string
}

func (s *personGcloudStub) use(t *testing.T) *personGcloudStub {
	t.Helper()
	oldLookPath, oldRun := reviewGcloudLookPath, reviewGcloudRun
	reviewGcloudLookPath = func(string) (string, error) {
		if s.lookPathErr != nil {
			return "", s.lookPathErr
		}
		return "/usr/bin/" + reviewGcloudBin, nil
	}
	reviewGcloudRun = func(ctx context.Context, args ...string) ([]byte, error) {
		s.mu.Lock()
		s.args = append(s.args, args)
		s.mu.Unlock()
		if len(args) >= 2 && args[0] == "config" {
			return []byte(s.configOut), s.configErr
		}
		return []byte(s.tokenOut), s.tokenErr
	}
	t.Cleanup(func() { reviewGcloudLookPath, reviewGcloudRun = oldLookPath, oldRun })
	return s
}

// personGcloudLoggedIn is gcloud's own listing for a person's own login, which
// is what every mint below that means to reach gcloud is run against.
const personGcloudLoggedIn = `{"core":{"account":"operator@example.invalid"}}`

// The ADC document fixtures, and the tokens they stand for. Every value is
// obviously a fixture: a client secret, a refresh token and an ID token are all
// credentials, and a literal shaped like a real one is a defect whether or not
// it is one (CLAUDE.md, "No secret-shaped literals").
const (
	adcClientIDFixture     = "a-fixture-client-id-not-a-credential"
	adcClientSecretFixture = "a-fixture-client-secret-not-a-credential"
	adcRefreshFixture      = "a-fixture-refresh-token-not-a-credential"
	adcTokenFixture        = "a-fixture-adc-id-token-not-a-credential"
	gcloudTokenFixture     = "a-fixture-gcloud-id-token-not-a-credential"

	adcAuthorizedUserDoc  = `{"type":"authorized_user","client_id":"` + adcClientIDFixture + `","client_secret":"` + adcClientSecretFixture + `","refresh_token":"` + adcRefreshFixture + `"}`
	adcServiceAccountDoc  = `{"type":"service_account","client_email":"run@proj.iam.gserviceaccount.com"}`
	adcExternalAccountDoc = `{"type":"external_account","audience":"//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/providers/x"}`
)

// personADCDocumentStub replaces the ADC document the mint reads. An empty doc
// is a machine with no ADC at all.
func personADCDocumentStub(t *testing.T, doc string) {
	t.Helper()
	old := personADCDocument
	personADCDocument = func() []byte { return []byte(doc) }
	t.Cleanup(func() { personADCDocument = old })
}

// personADCExchangeStub points the exchange at a server of the test's own and
// records the form of every request it receives (never its answer: the answer
// carries the token the fixture's document is exchanged for, and nothing here
// reads a real credential). answer is written by the test.
func personADCExchangeStub(t *testing.T, answer func(w http.ResponseWriter)) *[]url.Values {
	t.Helper()
	forms := &[]url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		*forms = append(*forms, form)
		answer(w)
	}))
	t.Cleanup(srv.Close)
	old := personADCTokenURL
	personADCTokenURL = srv.URL
	t.Cleanup(func() { personADCTokenURL = old })
	return forms
}

// TestPersonIdentityArgsIsTheAccountsOwnMint is the argv rule the gcloud
// fallback rests on: gcloud refuses --audiences outright for a user account, so
// a person's own login takes the plain mint — the token whose audience is
// gcloud's own client id, the second audience the credentials service's person
// class admits — while a service account takes the audience-scoped one, and an
// impersonated identity takes --include-email as well, because the email claim
// is what the service looks a caller up by and an impersonated mint's elevation
// call defaults it off.
func TestPersonIdentityArgsIsTheAccountsOwnMint(t *testing.T) {
	const url = "https://fugaro-credentials-abc-uc.a.run.app"
	// personGcloudConfig is gcloud's own JSON shape, and the three accounts
	// differ only in two nested strings: they are set field by field rather
	// than as composite literals that would restate that shape here.
	var user, service, impersonated personGcloudConfig
	service.Core.Account = "fugaro-run@proj-1234.iam.gserviceaccount.com"
	impersonated.Auth.ImpersonateServiceAccount = "fugaro-run@proj-1234.iam.gserviceaccount.com"

	for _, tc := range []struct {
		name string
		cfg  personGcloudConfig
		want []string
	}{
		{"a user account", user, []string{"auth", "print-identity-token", "--quiet"}},
		{"a logged-in service account", service, []string{"auth", "print-identity-token", "--audiences=" + url, "--quiet"}},
		{"an impersonated identity", impersonated, []string{"auth", "print-identity-token", "--audiences=" + url, "--include-email", "--quiet"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := personIdentityArgs(url, tc.cfg)
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("personIdentityArgs = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPersonIdentityMintsFromTheADCLogin is the whole of this task: a person's
// own Application Default Credentials mint the ID token every command presents,
// gcloud is not run at all, and what is sent is the document's OWN client id,
// client secret and refresh token — never a value written into this source.
func TestPersonIdentityMintsFromTheADCLogin(t *testing.T) {
	const url = "https://fugaro-credentials-abc-uc.a.run.app"
	personADCDocumentStub(t, adcAuthorizedUserDoc)
	forms := personADCExchangeStub(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id_token":"` + adcTokenFixture + `","access_token":"a-fixture-access-token"}`))
	})
	// gcloud is stubbed and must NOT be reached: a machine whose ADC answers
	// needs no gcloud login at all, which is the point of the change.
	gcloud := (&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)

	m, err := personIdentity(context.Background(), url, "a launch asks for an identity")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if m.Token != adcTokenFixture {
		t.Errorf("the mint answered %q, want the ADC login's own id_token", m.Token)
	}
	if len(gcloud.args) != 0 {
		t.Errorf("the mint ran gcloud %q, and a machine with an ADC login needs no gcloud", gcloud.args)
	}
	if m.Gcloud == nil {
		t.Fatalf("the mint carries no gcloud token, and a service one release behind refuses the ADC one")
	}
	if len(*forms) != 1 {
		t.Fatalf("the exchange was made %d times, want once", len(*forms))
	}
	form := (*forms)[0]
	for _, want := range []struct{ key, value string }{
		{"grant_type", "refresh_token"},
		{"client_id", adcClientIDFixture},
		{"client_secret", adcClientSecretFixture},
		{"refresh_token", adcRefreshFixture},
	} {
		if got := form.Get(want.key); got != want.value {
			t.Errorf("the exchange sent %s=%q, want the ADC document's own value", want.key, got)
		}
	}
}

// TestPersonIdentityFallsBackToGcloudWhenTheADCCannotAnswer: every machine this
// exchange cannot serve — no ADC, an unreadable document, a service account's,
// an impersonated account's or an external account's, and an endpoint that
// refuses the exchange — takes the gcloud mint unchanged, which is what nothing
// that worked before this release stops working means.
func TestPersonIdentityFallsBackToGcloudWhenTheADCCannotAnswer(t *testing.T) {
	const url = "https://fugaro-credentials-abc-uc.a.run.app"
	for _, tc := range []struct {
		name   string
		doc    string
		answer func(w http.ResponseWriter)
	}{
		{"no ADC at all", "", nil},
		{"a document that is not JSON", "not a document", nil},
		{"a service account's ADC", adcServiceAccountDoc, nil},
		{"an external account's ADC", adcExternalAccountDoc, nil},
		{"an authorized user's document with no secret", `{"type":"authorized_user","client_id":"a-fixture-client-id"}`, nil},
		{"an exchange the endpoint refuses", adcAuthorizedUserDoc, func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		}},
		{"an answer with no id_token", adcAuthorizedUserDoc, func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"access_token":"a-fixture-access-token"}`))
		}},
		{"an answer that is not JSON", adcAuthorizedUserDoc, func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`not an answer`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			personADCDocumentStub(t, tc.doc)
			forms := personADCExchangeStub(t, tc.answer)
			gcloud := (&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: gcloudTokenFixture}).use(t)

			m, err := personIdentity(context.Background(), url, "a launch asks for an identity")
			if err != nil {
				t.Fatalf("mint: %v", err)
			}
			if m.Token != gcloudTokenFixture {
				t.Errorf("the mint answered %q, want the gcloud minted token", m.Token)
			}
			if m.Gcloud != nil {
				t.Errorf("a gcloud minted token carries a gcloud fallback, and it IS the gcloud mint")
			}
			if len(gcloud.args) != 2 {
				t.Fatalf("the mint ran %q, want gcloud's own listing and then the mint", gcloud.args)
			}
			if len(*forms) > 1 {
				t.Errorf("the exchange was made %d times, want at most once", len(*forms))
			}
		})
	}
}

// TestPersonIdentityRefusesWithTheADCLoginWhenNoCredentialCanMint: a machine
// with neither an ADC nor a gcloud login is refused, and the refusal names the
// one command that answers it — `gcloud auth application-default login`, which
// is what the mint reads first and needs no gcloud login beside it.
func TestPersonIdentityRefusesWithTheADCLoginWhenNoCredentialCanMint(t *testing.T) {
	const url = "https://fugaro-credentials-abc-uc.a.run.app"
	for _, tc := range []struct {
		name string
		stub *personGcloudStub
		want string
	}{
		{"no gcloud on PATH", &personGcloudStub{lookPathErr: errors.New("not found")}, "is not on PATH"},
		{"no account configured", &personGcloudStub{configOut: `{}`}, "has no Google account"},
		{"the listing cannot be read", &personGcloudStub{configOut: `not json`}, "has no Google account"},
		{"the mint fails", &personGcloudStub{configOut: personGcloudLoggedIn, tokenErr: errors.New("gcloud said no")}, "could not be minted"},
		{"an empty answer", &personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: "  \n"}, "no usable identity token"},
		{"an answer with a newline inside", &personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: "one\ntwo\n"}, "no usable identity token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			personADCDocumentStub(t, "")
			tc.stub.use(t)

			m, err := personIdentity(context.Background(), url, "a launch asks for an identity")
			if ExitCode(err) != ExitUserError {
				t.Fatalf("mint = %q, %v, want a user error", m.Token, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "application-default login") {
				t.Errorf("the refusal does not name the fix, the ADC login: %v", err)
			}
			if m.Token != "" {
				t.Errorf("the refused mint answered %q, want no token at all", m.Token)
			}
		})
	}
}

// TestPersonIdentityPutsNoValueOfTheDocumentInARefusal: the ADC document is the
// person's own credential — a refresh token and a client secret — and nothing
// the exchange or the gcloud fallback answers with may carry one into a
// sentence (CLAUDE.md's credentials-service rule).
func TestPersonIdentityPutsNoValueOfTheDocumentInARefusal(t *testing.T) {
	const url = "https://fugaro-credentials-abc-uc.a.run.app"
	personADCDocumentStub(t, adcAuthorizedUserDoc)
	personADCExchangeStub(t, func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"` + adcRefreshFixture + `"}`))
	})
	(&personGcloudStub{lookPathErr: errors.New("not found")}).use(t)

	m, err := personIdentity(context.Background(), url, "a launch asks for an identity")
	if err == nil {
		t.Fatalf("the mint answered %q, and both ways of minting one are closed", m.Token)
	}
	for _, secret := range []string{adcRefreshFixture, adcClientSecretFixture, adcClientIDFixture, adcTokenFixture} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the refusal carries a value out of the person's ADC document: %v", err)
		}
	}
}

// TestPersonADCDocumentReadsTheOneTheLibrariesWould is the lookup order the
// Google libraries themselves make: GOOGLE_APPLICATION_CREDENTIALS first, then
// gcloud's own directory (CLOUDSDK_CONFIG, else ~/.config/gcloud) and the file
// `gcloud auth application-default login` writes there.
func TestPersonADCDocumentReadsTheOneTheLibrariesWould(t *testing.T) {
	write := func(dir, name, doc string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("building the fixture's ADC directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatalf("writing the fixture's ADC document: %v", err)
		}
		return path
	}
	// The real reader, not a stub: this test IS the lookup.
	reader := personADCDocumentFromDisk

	t.Run("GOOGLE_APPLICATION_CREDENTIALS", func(t *testing.T) {
		dir := t.TempDir()
		path := write(dir, "credentials.json", adcAuthorizedUserDoc)
		// CLOUDSDK_CONFIG names a file that would answer first if it were read.
		other := t.TempDir()
		write(other, personADCFileName, adcServiceAccountDoc)
		t.Setenv(personADCPathEnv, path)
		t.Setenv(personADCConfigEnv, other)
		if got := string(reader()); got != adcAuthorizedUserDoc {
			t.Errorf("the reader answered %q, want the document GOOGLE_APPLICATION_CREDENTIALS names", got)
		}
	})

	t.Run("CLOUDSDK_CONFIG", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, personADCFileName, adcAuthorizedUserDoc)
		t.Setenv(personADCPathEnv, "")
		t.Setenv(personADCConfigEnv, dir)
		if got := string(reader()); got != adcAuthorizedUserDoc {
			t.Errorf("the reader answered %q, want the document gcloud's own directory holds", got)
		}
	})

	t.Run("the default gcloud directory", func(t *testing.T) {
		home := t.TempDir()
		write(filepath.Join(home, ".config", "gcloud"), personADCFileName, adcAuthorizedUserDoc)
		t.Setenv(personADCPathEnv, "")
		t.Setenv(personADCConfigEnv, "")
		t.Setenv("HOME", home)
		if got := string(reader()); got != adcAuthorizedUserDoc {
			t.Errorf("the reader answered %q, want the document ~/.config/gcloud holds", got)
		}
	})

	t.Run("no ADC anywhere", func(t *testing.T) {
		t.Setenv(personADCPathEnv, "")
		t.Setenv(personADCConfigEnv, "")
		t.Setenv("HOME", t.TempDir())
		if got := reader(); len(got) != 0 {
			t.Errorf("the reader answered %q, want no document at all", got)
		}
	})
}

// TestPersonMintDoRetriesOnceWithTheGcloudToken is the version skew: a service
// deployed before this release refuses the token the ADC login minted, and the
// person's call is made once more with the gcloud minted one rather than left
// stranded. Cloud Run's IAM front door answers a token whose audience it does
// not recognise with 401 before the service sees it, so that status is retried
// the same way. Only those two answers are.
func TestPersonMintDoRetriesOnceWithTheGcloudToken(t *testing.T) {
	call := func(t *testing.T, srv *httptest.Server, tokens *[]string) func(context.Context, string) (*http.Response, error) {
		t.Helper()
		return func(ctx context.Context, token string) (*http.Response, error) {
			*tokens = append(*tokens, token)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/slip", nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			return srv.Client().Do(req)
		}
	}
	serve := func(statuses ...int) (*httptest.Server, *[]string) {
		seen := &[]string{}
		n := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*seen = append(*seen, r.Header.Get("Authorization"))
			status := statuses[len(statuses)-1]
			if n < len(statuses) {
				status = statuses[n]
			}
			n++
			w.WriteHeader(status)
		}))
		return srv, seen
	}

	for _, refused := range []int{http.StatusForbidden, http.StatusUnauthorized} {
		t.Run(fmt.Sprintf("the service refuses the ADC token with %d", refused), func(t *testing.T) {
			srv, seen := serve(refused, http.StatusOK)
			defer srv.Close()
			tokens := &[]string{}
			m := personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) { return gcloudTokenFixture, nil }}

			resp, err := personMintDo(context.Background(), m, call(t, srv, tokens))
			if err != nil {
				t.Fatalf("the call: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("the call answered %d, want the second attempt's answer", resp.StatusCode)
			}
			if len(*tokens) != 2 {
				t.Fatalf("the call was presented %q, want the ADC token and then the gcloud one", *tokens)
			}
			if (*tokens)[0] != adcTokenFixture || (*tokens)[1] != gcloudTokenFixture {
				t.Errorf("the call was presented %q, want the ADC token and then the gcloud one", *tokens)
			}
			if len(*seen) != 2 || (*seen)[1] != "Bearer "+gcloudTokenFixture {
				t.Errorf("the service was sent %q, want the gcloud token's bearer second", *seen)
			}
		})
	}

	t.Run("a gcloud minted token carries no second attempt", func(t *testing.T) {
		srv, _ := serve(http.StatusForbidden)
		defer srv.Close()
		tokens := &[]string{}
		if _, err := personMintDo(context.Background(), personMint{Token: gcloudTokenFixture}, call(t, srv, tokens)); err != nil {
			t.Fatalf("the call: %v", err)
		}
		if len(*tokens) != 1 {
			t.Errorf("the call was made %d times, want once: there is no second token to present", len(*tokens))
		}
	})

	t.Run("another refusal is not retried", func(t *testing.T) {
		srv, _ := serve(http.StatusServiceUnavailable)
		defer srv.Close()
		tokens := &[]string{}
		m := personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) { return gcloudTokenFixture, nil }}
		if _, err := personMintDo(context.Background(), m, call(t, srv, tokens)); err != nil {
			t.Fatalf("the call: %v", err)
		}
		if len(*tokens) != 1 {
			t.Errorf("the call was made %d times, want once: only the service's identity refusal is answered with a second token", len(*tokens))
		}
	})

	t.Run("a fallback that cannot mint leaves the service's own answer", func(t *testing.T) {
		srv, _ := serve(http.StatusForbidden)
		defer srv.Close()
		tokens := &[]string{}
		m := personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) {
			return "", errors.New("no gcloud login")
		}}
		resp, err := personMintDo(context.Background(), m, call(t, srv, tokens))
		if err != nil {
			t.Fatalf("the call: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("the call answered %d, want the service's own refusal", resp.StatusCode)
		}
		if len(*tokens) != 1 {
			t.Errorf("the call was made %d times, want once", len(*tokens))
		}
	})
}

// TestPersonMintTokensAnswerTheTwoIdentitiesOfOneMint is the read mint's half of
// the skew: the credentials service's read client presents `present` and, when
// the service refuses it, presents `alternate` — the gcloud-minted token of the
// same mint, minted once and only for that, while `present` keeps answering the
// ADC token so a service that admits it is never handed the other one.
func TestPersonMintTokensAnswerTheTwoIdentitiesOfOneMint(t *testing.T) {
	asked := 0
	present, alternate := personMintTokens(func(context.Context) (personMint, error) {
		asked++
		return personMint{Token: adcTokenFixture, Gcloud: func(context.Context) (string, error) {
			return gcloudTokenFixture, nil
		}}, nil
	})
	for i := 0; i < 3; i++ {
		got, err := present(context.Background())
		if err != nil {
			t.Fatalf("present, ask %d: %v", i+1, err)
		}
		if got != adcTokenFixture {
			t.Errorf("present answered %q, want the ADC token every time", got)
		}
	}
	got, err := alternate(context.Background())
	if err != nil {
		t.Fatalf("alternate: %v", err)
	}
	if got != gcloudTokenFixture {
		t.Errorf("alternate answered %q, want the gcloud token", got)
	}
	if asked != 1 {
		t.Errorf("the mint was made %d times, want once: a read presents two tokens of one mint, not two mints", asked)
	}
}

// TestPersonMintTokensRemintsNearExpiry: a process that holds one provider for
// longer than an ID token lives -- a long `fugaro update` -- must present a
// fresh token rather than an expired one, so the cache re-mints once the token
// it holds is within personMintRefreshSkew of its `exp`. A token whose `exp`
// cannot be read is kept for the life of the closure, which is all a token of
// unknown life allows.
func TestPersonMintTokensRemintsNearExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := personMintNow
	personMintNow = func() time.Time { return now }
	t.Cleanup(func() { personMintNow = old })

	asked := 0
	present, _ := personMintTokens(func(context.Context) (personMint, error) {
		asked++
		return personMint{Token: personJWTFixture(t, now.Add(time.Hour))}, nil
	})
	first, err := present(context.Background())
	if err != nil {
		t.Fatalf("present: %v", err)
	}
	if again, err := present(context.Background()); err != nil || again != first {
		t.Fatalf("present = %q, %v; want the cached token %q", again, err, first)
	}
	if asked != 1 {
		t.Fatalf("the mint was made %d times, want once while the token is fresh", asked)
	}
	// Past exp minus the skew: the cached token is minted again.
	now = now.Add(time.Hour - personMintRefreshSkew + time.Minute)
	fresh, err := present(context.Background())
	if err != nil {
		t.Fatalf("present near expiry: %v", err)
	}
	if asked != 2 {
		t.Errorf("the mint was made %d times, want a second one near the token's exp", asked)
	}
	if fresh == first {
		t.Errorf("present answered the near-expiry token %q, want a freshly minted one", fresh)
	}
}

// TestPersonMintTokensKeepsATokenOfUnknownExpiry: a token this code cannot read
// an `exp` from is cached for the life of the closure rather than minted on
// every call.
func TestPersonMintTokensKeepsATokenOfUnknownExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	old := personMintNow
	personMintNow = func() time.Time { return now }
	t.Cleanup(func() { personMintNow = old })

	asked := 0
	present, _ := personMintTokens(func(context.Context) (personMint, error) {
		asked++
		return personMint{Token: adcTokenFixture}, nil
	})
	for i := 0; i < 3; i++ {
		now = now.Add(30 * time.Minute)
		if got, err := present(context.Background()); err != nil || got != adcTokenFixture {
			t.Fatalf("present, ask %d = %q, %v", i+1, got, err)
		}
	}
	if asked != 1 {
		t.Errorf("the mint was made %d times, want once: a token with no readable exp is cached", asked)
	}
}

// personJWTFixture is a token shaped like the ID token Google mints, carrying
// only the claim personTokenExpiry reads: three dot-separated parts and a
// payload with an `exp`. It is not a credential and is signed by nothing.
func personJWTFixture(t *testing.T, exp time.Time) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"exp": exp.Unix()})
	if err != nil {
		t.Fatalf("the payload fixture: %v", err)
	}
	return "a-fixture-jwt-header." + base64.RawURLEncoding.EncodeToString(payload) + ".a-fixture-signature"
}

// TestPersonMintTokensAlternateRefusesAMintWithOneWay: a machine whose token
// comes from gcloud alone has no other one to present, and the read mint keeps
// the service's own answer rather than asking twice with the same token.
func TestPersonMintTokensAlternateRefusesAMintWithOneWay(t *testing.T) {
	present, alternate := personMintTokens(func(context.Context) (personMint, error) {
		return personMint{Token: gcloudTokenFixture}, nil
	})
	if got, err := present(context.Background()); err != nil || got != gcloudTokenFixture {
		t.Fatalf("present = %q, %v", got, err)
	}
	if _, err := alternate(context.Background()); err == nil {
		t.Error("alternate minted a token for a mint that has one way")
	}
}

// expiredLogin is a machine whose gcloud login needs re-authentication.
func expiredLogin(t *testing.T) *personGcloudStub {
	t.Helper()
	personADCDocumentStub(t, "")
	return (&personGcloudStub{configOut: personGcloudLoggedIn, tokenErr: gcloudexec.ErrReauth}).use(t)
}

func TestPersonIdentityReauthNamesGcloudAuthLogin(t *testing.T) {
	expiredLogin(t)
	_, err := personIdentity(context.Background(), "https://svc.invalid", "a launch asks for an identity")
	const want = "gcloud login expired: run gcloud auth login, then run the command again"
	if ExitCode(err) != ExitUserError || err.Error() != want {
		t.Errorf("mint err = %v, want the user error %q", err, want)
	}
}

func TestPersonIdentityReauthFailsOncePerRun(t *testing.T) {
	gcloud := expiredLogin(t)
	cmd := newUpdateCmd()
	cmd.SetContext(context.Background())
	if err := cmd.PreRunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	const want = "gcloud login expired: run gcloud auth login, then fugaro update again"
	for i := 0; i < 3; i++ {
		_, err := personIdentity(cmd.Context(), "https://svc.invalid", "a launch asks for an identity")
		if err == nil || err.Error() != want {
			t.Errorf("mint %d err = %v, want %q", i+1, err, want)
		}
	}
	if len(gcloud.args) != 2 {
		t.Errorf("gcloud ran %q, want the first mint's two calls only", gcloud.args)
	}
}

func TestPersonIdentityReauthIsNotRememberedAcrossRuns(t *testing.T) {
	for name, ctx := range map[string]func() context.Context{
		"a long-lived process": context.Background,
		"the next update":      func() context.Context { return withGcloudReauthMemo(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			gcloud := expiredLogin(t)
			if _, err := personIdentity(ctx(), "https://svc.invalid", "a launch asks for an identity"); err == nil {
				t.Fatal("the expired login minted")
			}
			gcloud.tokenErr, gcloud.tokenOut = nil, gcloudTokenFixture
			if m, err := personIdentity(ctx(), "https://svc.invalid", "a launch asks for an identity"); err != nil || m.Token != gcloudTokenFixture {
				t.Errorf("after logging in again: %q, %v", m.Token, err)
			}
		})
	}
}
