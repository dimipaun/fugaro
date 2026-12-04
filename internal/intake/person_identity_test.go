package intake

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// behindFrontEnd is a call as it reaches the intake behind Cloud Run's front
// end: Authorization is the front end's own value and the person's token is in
// HeaderPersonIdentity. The intake is a person service, so it reads the token
// the way the credentials service's own person routes do.
func behindFrontEnd(tok string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Authorization", "front-end-rewritten")
		if tok != "" {
			r.Header.Set(credsvc.HeaderPersonIdentity, tok)
		}
	}
}

// postWith sends one route's body with the request built by set, so a test can
// present the headers the front end would leave.
func (f *fixture) postWith(t *testing.T, path, body string, set func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	set(r)
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	return w
}

// ownContainer seeds a per-user container of the intake's own shape, so the
// routes that write into or remove one that exists (version, delete) have one.
func ownContainer(f *fixture, id string) {
	f.store.containers[id] = Secret{ID: id, Annotations: map[string]string{
		AnnotationOwnerSub:   testOwnerSub,
		AnnotationOwnerEmail: testOwnerEmail,
		AnnotationCreatedBy:  testOwnerEmail,
	}}
}

// TestTheIntakeReadsTheTokenTheFrontEndMovedToTheIdentityHeader: every route
// serves a person whose token arrives in HeaderPersonIdentity because the front
// end replaced Authorization, exactly as the credentials service's person
// routes do (credsvc.PersonBearerFromHTTP). Without this, every route a person
// calls would be refused behind the deployment's front end.
func TestTheIntakeReadsTheTokenTheFrontEndMovedToTheIdentityHeader(t *testing.T) {
	id := secretname.UserPrefix + testOwnerSub + "_api-key"
	for _, route := range []struct {
		name string
		path string
		body string
	}{
		{"create", CreatePath, createBody(ScopeUser, "api-key", testValue)},
		{"version", VersionPath, createBody(ScopeUser, "api-key", testValue)},
		{"list", ListPath, `{"scope":"user"}`},
		{"delete", DeletePath, `{"scope":"user","name":"api-key"}`},
	} {
		t.Run(route.name, func(t *testing.T) {
			f := member(t)
			ownContainer(f, id)
			tok := f.token(t, testOwnerEmail, testOwnerSub)
			w := f.postWith(t, route.path, route.body, behindFrontEnd(tok))
			if w.Code != http.StatusOK {
				t.Fatalf("%s behind the front end: got %d %s, want 200", route.name, w.Code, w.Body.String())
			}
		})
	}
}

// TestTheIntakeRefusesACallWithNoTokenInEitherHeader: the identity header is a
// second way to present the token, not a way past the check. A call that
// presents neither it nor a bearer Authorization is a caller the class does not
// admit, as before.
func TestTheIntakeRefusesACallWithNoTokenInEitherHeader(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*http.Request)
	}{
		{"no headers at all", func(*http.Request) {}},
		{"only the front end's Authorization", behindFrontEnd("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := member(t)
			w := f.postWith(t, ListPath, `{"scope":"user"}`, tc.set)
			if w.Code != http.StatusForbidden || errorType(t, w) != ErrorUnverifiedLauncher {
				t.Fatalf("a call with %s: got %d %s, want 403 %s", tc.name, w.Code, errorType(t, w), ErrorUnverifiedLauncher)
			}
		})
	}
}
