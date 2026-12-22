package cli

//fugaro:labels personid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
)

// gitprov cannot import credsvc, so both clients spell the person identity
// header as a literal; what they send is held to the service's name here.
func TestGitProviderClientsSendTheServicesPersonIdentityHeader(t *testing.T) {
	const tok = "id-token"
	idToken := func(context.Context) (string, error) { return tok, nil }
	for name, call := range map[string]func(url string){
		"github mint": func(url string) {
			(&github.ServiceReadTokens{URL: url, Repository: "o/r", IDToken: idToken}).Token(context.Background(), 0)
		},
		"bitbucket proxy": func(url string) {
			p, err := bitbucket.PersonProxy(url, "w", "s", idToken, nil)
			if err != nil {
				t.Fatal(err)
			}
			p.Repository(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Values(credsvc.HeaderPersonIdentity)
				http.Error(w, "{}", http.StatusTeapot)
			}))
			t.Cleanup(srv.Close)
			call(srv.URL)
			if len(got) != 1 || got[0] != tok {
				t.Errorf("%s: %s = %q, want the token once", name, credsvc.HeaderPersonIdentity, got)
			}
		})
	}
}
