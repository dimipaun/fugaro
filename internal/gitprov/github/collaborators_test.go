package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// collaboratorsServer signs in and serves pages; past the last it repeats it
// when endless.
func collaboratorsServer(t *testing.T, status int, endless bool, pages ...string) (Options, *string) {
	t.Helper()
	mint, asked := "", 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/app/installation", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"id":11}`) })
	mux.HandleFunc("POST /app/installations/11/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mint = string(raw)
		io.WriteString(w, `{"token":"minted","expires_at":"2099-01-01T00:00:00Z"}`)
	})
	mux.HandleFunc("GET /repos/acme/app/collaborators", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer minted" {
			t.Error("the listing was not asked with the minted token")
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		page := pages[min(asked, len(pages)-1)]
		asked++
		if endless || asked < len(pages) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/repos/acme/app/collaborators?page=%d>; rel="next"`, r.Host, asked+1))
		}
		io.WriteString(w, page)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	o := appRepoOpts(t, srv.URL)
	o.Owner, o.Repo = "acme", "app"
	return o, &mint
}

func TestCollaborators(t *testing.T) {
	o, mint := collaboratorsServer(t, http.StatusOK, false,
		`[{"id":1001,"login":"ana","type":"User","name":"Ana"},{"id":1003,"login":"ci[bot]","type":"Bot"}]`,
		`[{"id":1002,"login":"ben","type":"User"},{"login":"ghost","type":"User"}]`)
	got, err := Collaborators(context.Background(), o)
	want := []Collaborator{{ID: "1001", Handle: "ana", Name: "Ana"}, {ID: "1002", Handle: "ben"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Collaborators = %v, %v, want %v", got, err, want)
	}
	if !strings.Contains(*mint, `"permissions":{"metadata":"read"}`) || !strings.Contains(*mint, `"repositories":["app"]`) {
		t.Errorf("the token was minted with %s", *mint)
	}

	o, _ = collaboratorsServer(t, http.StatusOK, true, `[]`)
	if _, err := Collaborators(context.Background(), o); !errors.Is(err, ErrTooManyCollaborators) {
		t.Errorf("an endless listing = %v", err)
	}
	o, _ = collaboratorsServer(t, http.StatusForbidden, false)
	var se *httpjson.StatusError
	if _, err := Collaborators(context.Background(), o); !errors.As(err, &se) || se.Status != http.StatusForbidden {
		t.Errorf("a refused listing = %v", err)
	}
}
