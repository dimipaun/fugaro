package credsvc

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

const testPublicService = "fugaro-mobile@" + testFirebase + ".iam.gserviceaccount.com"

var testSessionUID = "m~" + base64.RawURLEncoding.EncodeToString(make([]byte, 16))

func (e *identityE2E) accountToken(email string, mutate ...func(map[string]any)) string {
	return e.jobToken(append([]func(map[string]any){func(c map[string]any) { c["email"] = email }}, mutate...)...)
}

func (e *identityE2E) sessionSigner() SessionSigner {
	return SessionSigner{URL: e.http.URL, Client: e.http.Client(), IDToken: func(_ context.Context, audience string) (string, error) {
		if audience != e.http.URL {
			return "", errors.New("asked for another service's token")
		}
		return e.accountToken(testPublicService), nil
	}}
}

// The public service gets a device's session and its own sign-in, and no claim of
// a run, a pairing or a message consumer in either.
func TestSessionRouteSignsForThePublicService(t *testing.T) {
	e := newIdentityE2E(t)
	c := e.sessionSigner()
	dev, err := c.Mint(t.Context(), mobilesession.MintRequest{UID: testSessionUID, Role: accesslib.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	own, err := c.MintService(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tok, uid string
		claims   map[string]any
	}{
		{dev.Token, testSessionUID, map[string]any{"mu": testSessionUID, "mr": "viewer"}},
		{own, "s~mobile", map[string]any{"ms": testProject}},
	} {
		got := tokenPayload(t, tc.tok)
		claims, _ := got["claims"].(map[string]any)
		if got["uid"] != tc.uid || got["iss"] != testClaimSigner || len(claims) != len(tc.claims) {
			t.Errorf("signed %v", got)
		}
		for k, v := range tc.claims {
			if claims[k] != v {
				t.Errorf("claim %s is %v, want %v", k, claims[k], v)
			}
		}
	}
}

func TestSessionRouteRefusesEveryOtherCallerAndSession(t *testing.T) {
	e := newIdentityE2E(t)
	device := `{"kind":"device","uid":"` + testSessionUID + `"}`
	for name, tok := range map[string]string{
		"nobody":              "",
		"a person":            e.launcherToken(),
		"a run's job":         e.jobToken(),
		"a roster account":    e.accountToken(testRosterSA),
		"the orchestrator":    e.accountToken(testOrchestratorSA),
		"the intake":          e.accountToken(testIntakeAccount),
		"the lent operator":   e.accountToken("fugaro-person-operator@" + testFirebase + ".iam.gserviceaccount.com"),
		"another project's":   e.accountToken("fugaro-mobile@elsewhere.iam.gserviceaccount.com"),
		"a signed-in device":  e.computerToken(testSessionUID),
		"for another service": e.accountToken(testPublicService, func(c map[string]any) { c["aud"] = "https://other.example" }),
		"for gcloud":          e.accountToken(testPublicService, func(c map[string]any) { c["aud"] = GcloudAudience }),
	} {
		resp, body := e.post(t, identitywire.SessionPath, device, tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s is answered %d %s", name, resp.StatusCode, body)
		}
	}
	for _, body := range []string{
		`{}`, `{"kind":"run"}`, `{"kind":"service","uid":"s~mobile"}`,
		`{"kind":"device","uid":"s~mobile"}`, `{"kind":"device","uid":"p~AAAAAAAAAAAAAAAAAAAAAA"}`,
		`{"kind":"device","uid":"` + e.slug + `/` + e.run + `"}`,
		`{"kind":"device","uid":"` + testSessionUID + `","role":"owner"}`,
		`{"kind":"device","uid":"` + testSessionUID + `","claims":{"fr":"r"}}`,
	} {
		resp, answer := e.post(t, identitywire.SessionPath, body, e.accountToken(testPublicService))
		if resp.StatusCode != StatusRequestRefused {
			t.Errorf("%s is answered %d %s", body, resp.StatusCode, answer)
		}
	}
}

// A service told of no public service, as a workspace's is, signs for nobody.
func TestSessionRouteWithNoPublicService(t *testing.T) {
	f := newFixtureWith(t, func(cfg *AuthConfig) { cfg.PublicServiceAccount = "" })
	tok := f.jobToken(func(c map[string]any) { c["email"] = testPublicService })
	if got, err := f.auth.VerifyPublicService(t.Context(), tok); got != "" || !errors.Is(err, ErrUnverifiedJob) {
		t.Errorf("admitted %q, %v", got, err)
	}
}

func TestSessionSignerNamesNoTokenInAFailure(t *testing.T) {
	e := newIdentityE2E(t, func(_ *svc, cfg *Config) { cfg.Identity.Signer = "" })
	tok, err := e.sessionSigner().MintService(t.Context())
	if tok != "" || err == nil || err.Error() != "the credentials service signed nothing: 503 "+identitywire.RefusalNotServed {
		t.Errorf("answered %v", err)
	}
	c := e.sessionSigner()
	c.Client = &http.Client{Transport: e2eUnreachableTransport{}}
	if got, err := c.Mint(t.Context(), mobilesession.MintRequest{UID: testSessionUID}); got.Token != "" || err == nil {
		t.Errorf("an unreachable service signed: %v", err)
	}
}
