package credsvc

// The build-credentials route's removal (D3815). One thing this file pins: a
// repository's build is no caller class of this service any more, so the path
// it asked on is no route at all and the address its account was derived from
// is an unknown class.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// buildCredsPath is the path of the route D3815 removed. It is a literal rather
// than a constant the service still carries, because the point is that the
// service serves nothing here.
const buildCredsPath = "/v1/build/credentials"

// TestBuildCredentialsRouteIsUnknown is this task's red step. Before D3815 the
// path answered a repository's build its own repository's credentials; now it
// is refused as an unknown route, with the same 404 not_found every other path
// this service does not serve is answered.
func TestBuildCredentialsRouteIsUnknown(t *testing.T) {
	s := newSvc(t)
	// The call carries a job token, so the refusal is the route's own and not a
	// missing credential's: the path is no route at all and the service refuses
	// it before it looks at any caller.
	resp, body := s.postRaw(t, http.MethodPost, buildCredsPath, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+s.jobToken())
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("POST %s is answered %d, want 404: this service serves no such route", buildCredsPath, resp.StatusCode)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != "not_found" {
		t.Errorf("the refusal is %q, want not_found", e.Error)
	}
	for _, p := range []string{MessagesPath, BuildTokenPath, WorkflowSecretsPath} {
		if !strings.Contains(e.Message, p) {
			t.Errorf("the 404's sentence does not name the route %q: %s", p, e.Message)
		}
	}
	if strings.Contains(e.Message, buildCredsPath) {
		t.Errorf("the 404's sentence still names %s: the route is gone and the sentence names only the routes this service serves", buildCredsPath)
	}
}

// TestVerifyOnlyKnownClasses: the service verifies only the caller classes it
// knows. The project's catalog-build identity is one and is served on its own
// route; the repository build account D3815 removed is not, so a token naming
// its address — derived here exactly as the repository root deployed it — is
// refused on that same route as an unknown class.
func TestVerifyOnlyKnownClasses(t *testing.T) {
	s, _ := buildSvc(t, nil)
	body := buildBody(t, buildRequestBody{
		Entry: buildEntry, BuildID: buildBuildID, Provider: gitprov.KindGitHub,
		Repositories: []string{testRepoPath}, TTLSeconds: 600, AppID: testAppID,
	})

	resp, b := s.buildCall(t, body, s.buildToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the build route refused the project's build identity: HTTP %d %s", resp.StatusCode, b)
	}

	// A per-repository build account: the class D3815 removed, whose ID the
	// release behind derived from the repository (fugaro-b-<slug>-<hash>) and
	// which no release derives any more.
	removed := serviceAccountEmail("fugaro-b-acme-app-00000000", testFirebase)
	resp, b = s.buildCall(t, body, s.jobToken(func(c map[string]any) { c["email"] = removed }))
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("the build route served a repository's build account, which D3815 removed: %s", b)
	}
	if e := refusal(t, resp.StatusCode, b); e.Error != ErrorUnverifiedJobIdentity {
		t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorUnverifiedJobIdentity, e.Message)
	}
}
