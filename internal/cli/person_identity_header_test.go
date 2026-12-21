package cli

//fugaro:labels unplaced

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

// TestPersonCallsPresentTheTokenInBothHeaders: behind Cloud Run's front end the
// service reads the person's own token from X-Fugaro-Person-Identity, so a call
// that sent Authorization alone was refused for a person on the roster.
func TestPersonCallsPresentTheTokenInBothHeaders(t *testing.T) {
	const tok = "the-token"
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"x","message":"x"}`))
	}))
	defer srv.Close()
	mint := func(context.Context, string, string) (personMint, error) { return personMint{Token: tok}, nil }
	wasPool, wasGrant, wasDesignate := accountsPoolPersonalIdentity, personGrantIdentity, accountsPoolDesignateIdentity
	accountsPoolPersonalIdentity, personGrantIdentity, accountsPoolDesignateIdentity = mint, mint, mint
	t.Cleanup(func() {
		accountsPoolPersonalIdentity, personGrantIdentity, accountsPoolDesignateIdentity = wasPool, wasGrant, wasDesignate
	})
	// The pause cancel mints through gcloud (no ADC here, gcloud answered by the stub).
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
	(&personGcloudStub{configOut: personGcloudLoggedIn, tokenOut: tok}).use(t)

	for name, call := range map[string]func(){
		"pause cancel": func() {
			_ = cancelPauseOver(context.Background(), srv.URL, credsvc.PauseCancelRequest{Slug: "a", Run: "20261120-090000-abcd"})
		},
		"identity probe": func() {
			_, _ = probeIssuer(context.Background(), srv.URL, func(context.Context, string) (personMint, error) { return personMint{Token: tok}, nil })
		},
		"personal pool": func() {
			_, _ = personalPoolPost(context.Background(), srv.URL, credsvc.PersonalPoolPath, credsvc.PersonalPoolRequest{}, "declared")
		},
		"pool designation": func() {
			_, _ = accountsPoolDesignateOver(context.Background(), srv.URL, credsvc.PoolDesignateRequest{})
		},
		"workspace grant": func() {
			_, _ = personGrantOverService(context.Background(), srv.URL, creds.PersonGrantRequest{})
		},
		"person check": func() {
			c := &creds.ServicePersonCheck{URL: srv.URL, IDToken: func(context.Context) (string, error) { return tok, nil }}
			_, _ = c.BitbucketTokens(context.Background())
		},
		"person act": func() {
			a := &creds.ServicePersonAct{URL: srv.URL, IDToken: func(context.Context) (string, error) { return tok, nil }}
			_, _ = a.ConfigMirror(context.Background(), creds.ConfigMirrorLayer, 1, "m")
		},
	} {
		t.Run(name, func(t *testing.T) {
			got = nil
			call()
			if got == nil {
				t.Fatal("the call never reached the service")
			}
			if v := got.Get("Authorization"); v != "Bearer "+tok {
				t.Errorf("Authorization = %q, want the bearer", v)
			}
			if v := got.Get(credsvc.HeaderPersonIdentity); v != tok {
				t.Errorf("%s = %q, want the person's token", credsvc.HeaderPersonIdentity, v)
			}
		})
	}
}
