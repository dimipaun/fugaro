package cli

//fugaro:labels githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// standPersonCheck puts a credentials service answering the check route with h
// in place of the installation's, and a person token that is no credential.
func standPersonCheck(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	was := appPersonCheck
	appPersonCheck = func(*localcfg.Config) (*creds.ServicePersonCheck, error) {
		return &creds.ServicePersonCheck{URL: srv.URL, HTTP: srv.Client(), IDToken: func(context.Context) (string, error) { return "person-token", nil }}, nil
	}
	t.Cleanup(func() { appPersonCheck = was })
	return srv
}

func TestAppCheckAsksTheService(t *testing.T) {
	var path, auth string
	var req creds.PersonCheckRequest
	standPersonCheck(t, func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(creds.PersonCheckAnswer{Installation: &creds.PersonCheckInstallation{Installed: true}})
	})
	c := checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora"}, "acme/app", "12345")
	if c.Verdict != appFine || path != creds.PersonCheckPath || auth != "Bearer person-token" ||
		req.Check != creds.PersonCheckApp || req.AppID != "12345" || req.Repository != "acme/app" {
		t.Fatalf("%+v: asked %s as %q with %+v", c, path, auth, req)
	}
}

// No App check reads a key: a Secret Manager read is an error, and the doctor
// check, the sync listing and the unit check all answer without one.
func TestAppCheckReadsNoKey(t *testing.T) {
	was := readSecretValue
	readSecretValue = func(context.Context, *localcfg.Config, string) ([]byte, error) {
		t.Error("an App check reached Secret Manager")
		return nil, errors.New("no secret may be read")
	}
	t.Cleanup(func() { readSecretValue = was })
	standPersonCheck(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(creds.PersonCheckAnswer{Installation: &creds.PersonCheckInstallation{Installed: true}})
	})
	if c := checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora"}, "acme/app", "12345"); c.Verdict != appFine {
		t.Fatalf("%+v", c)
	}
	r, _ := doctorApp(t, creds.PersonCheckAnswer{Installation: &creds.PersonCheckInstallation{Installed: true}}, false)
	if c, ok := doctorCheckByID(doctorAppChecks(t), "github-app:acme/app"); !ok || !c.OK {
		t.Fatalf("doctor: %+v %v", c, ok)
	}
	if a := r.sm.Accessed(); len(a) != 0 {
		t.Errorf("doctor read %v", a)
	}
}

func TestProjectSyncListsThroughService(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     projectpolicy.Version,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"},
	})
	g := newSyncRig(t, "acme/app", "Acme/New")
	out, _, err := execute(t, "project", "sync", "--github-app-id", "12345", "--github-app-key", "--check")
	if err != nil || !strings.Contains(out, "github/acme/new") || g.asked != 1 || len(g.reads) != 0 {
		t.Fatalf("%v asked %d reads %v\n%s", err, g.asked, g.reads, out)
	}
	// The service down is one line naming doctor.
	standPersonCheck(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	_, _, err = execute(t, "project", "sync", "--github-app-id", "12345", "--github-app-key", "--check")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), " doctor") {
		t.Fatalf("err = %v, want one line naming doctor", err)
	}
}
