package github

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestActionsTokenSetAndTheOthers(t *testing.T) {
	if want := map[string]string{"actions": "read"}; !maps.Equal(ActionsTokenPermissions(), want) {
		t.Errorf("the Actions set is %v, want %v", ActionsTokenPermissions(), want)
	}
	for name, set := range map[string]map[string]string{"run": RunTokenPermissions(), "build": BuildTokenPermissions(), "review": ReviewTokenPermissions(), "required": RequiredPermissions()} {
		if set["actions"] != "" {
			t.Errorf("the %s set asks for actions: %q", name, set["actions"])
		}
	}
}

// The permission is optional: absent it is not missing, held it is not extra,
// and a write is extra.
func TestActionsTokenPermissionIsOptional(t *testing.T) {
	for level, want := range map[string]struct{ optional, extra int }{"": {1, 0}, "read": {0, 0}, "write": {0, 1}, "triage": {1, 1}} {
		perms := map[string]string{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read"}
		if level != "" {
			perms["actions"] = level
		}
		srv, _ := installServer(t, http.StatusOK, perms)
		rep, err := CheckInstallation(context.Background(), checkOpts(t, srv.URL))
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Missing) != 0 || len(rep.Optional) != want.optional || len(rep.Extra) != want.extra {
			t.Errorf("actions %q: %+v", level, rep)
		}
		if want.optional == 1 && rep.Optional[0].Display() != "Actions: Read" {
			t.Errorf("optional gap is %q", rep.Optional[0].Display())
		}
	}
}

func TestActionsTokenSource(t *testing.T) {
	now := time.Date(2026, 10, 22, 10, 0, 0, 0, time.UTC)
	f := newServiceFake(t, now)
	s := &ServiceTokens{
		URL: f.srv.URL, AppID: "1234", Job: "fugaro-run-job",
		RunIDToken: func() string { return "run-identity-token" },
		IDToken:    func(context.Context) (string, error) { return "job-id-token", nil },
		Now:        func() time.Time { return now },
	}
	for range 2 {
		if _, _, err := s.Actions().Token(context.Background(), time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Token(context.Background(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if f.minted() != 2 {
		t.Fatalf("%d calls, want one for the Actions token (cached) and one for the run's", f.minted())
	}
	if req, _ := f.call(0); req.URL.Path != ServiceActionsTokenPath {
		t.Errorf("asked at %s", req.URL.Path)
	}
	// A service of an earlier release has no route: one line, naming doctor.
	old := newServiceFake(t, now)
	old.status = http.StatusNotFound
	s = &ServiceTokens{URL: old.srv.URL, RunIDToken: s.RunIDToken, IDToken: s.IDToken}
	_, _, err := s.Actions().Token(context.Background(), time.Minute)
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "fugaro doctor --check-github-app") {
		t.Errorf("error %v, want one line naming doctor --check-github-app", err)
	}
}
