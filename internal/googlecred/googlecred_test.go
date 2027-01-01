package googlecred

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type fake struct{ name string }

func (f fake) TokenSource(ctx context.Context) oauth2.TokenSource {
	return source(func() (*oauth2.Token, error) { return &oauth2.Token{AccessToken: f.name}, ctx.Err() })
}
func (f fake) Person() (string, string) { return f.name + "@example.com", "1" }
func (f fake) FrontDoorToken(_ context.Context, service string) (string, error) {
	return "door of " + f.name + " to " + service, nil
}
func (f fake) PersonToken(context.Context) (string, error) { return firebaseToken, nil }

type source func() (*oauth2.Token, error)

func (s source) Token() (*oauth2.Token, error) { return s() }

var firebaseToken = "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://securetoken.google.com/fp"}`)) + ".s"

func register(t *testing.T, name string, opened *int, addresses ...string) {
	t.Helper()
	t.Setenv(EnvFile, "")
	t.Cleanup(Reset)
	Register(name, func() Provider {
		if opened != nil {
			*opened++
		}
		return fake{name}
	}, addresses...)
}

func TestSessionsStayWithTheirProject(t *testing.T) {
	opened := 0
	register(t, "one", &opened, "gs://fugaro-runs-one", "https://svc-one.a.run.app/", "https://shared.example")
	register(t, "two", nil, "gs://fugaro-runs-two", "https://shared.example")
	if opened != 0 {
		t.Error("a session was read before a credential was wanted")
	}
	for address, want := range map[string]string{
		"one": "one", "gs://fugaro-runs-one?x=y": "one", "https://SVC-one.a.run.app/v1/x": "one",
		"two": "two", "gs://fugaro-runs-two": "two",
		"https://shared.example": "", "gs://other": "", "three": "", "": "",
	} {
		got := ""
		if p := For(address); p != nil {
			got = p.(fake).name
		}
		if got != want {
			t.Errorf("%q answers %q, want %q", address, got, want)
		}
	}
	if opened != 1 {
		t.Errorf("the session was read %d times", opened)
	}
	t.Setenv(EnvFile, "/nonexistent")
	if For("one") != nil {
		t.Error("a session stands before the credential file the environment names")
	}
}

func TestTokenSourceOutlivesItsContext(t *testing.T) {
	register(t, "one", nil)
	ctx, cancel := context.WithCancel(t.Context())
	src, err := TokenSource(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if tok, err := src.Token(); err != nil || tok.AccessToken != "one" {
		t.Errorf("token %v, %v", tok, err)
	}
}

func TestAuthorize(t *testing.T) {
	register(t, "one", nil, "https://svc.example")
	for name, c := range map[string]struct{ url, token, door string }{
		"a session":            {"https://svc.example/v1/x", firebaseToken, "door of one to https://svc.example"},
		"a Google token":       {"https://svc.example/v1/x", "g.o.o", "g.o.o"},
		"another's address":    {"https://other.example/v1/x", firebaseToken, firebaseToken},
		"a token of any shape": {"https://svc.example/v1/x", "opaque", "opaque"},
	} {
		r, err := http.NewRequest(http.MethodPost, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := Authorize(r, c.token); err != nil {
			t.Fatal(err)
		}
		if a, p := r.Header.Get("Authorization"), r.Header.Get(PersonHeader); a != "Bearer "+c.door || p != c.token {
			t.Errorf("%s: Authorization %q, person %q", name, a, p)
		}
	}
}

func TestALaterSignInIsNoticed(t *testing.T) {
	t.Setenv(EnvFile, "")
	t.Cleanup(Reset)
	old := askAgain
	t.Cleanup(func() { askAgain = old })
	var session Provider
	asked := 0
	Register("one", func() Provider { asked++; return session })
	askAgain = time.Hour
	if For("one") != nil || For("one") != nil || asked != 1 {
		t.Errorf("no session was asked about %d times within the hour", asked)
	}
	session, askAgain = fake{"one"}, 0
	if For("one") == nil {
		t.Error("a session made later is not seen")
	}
	session = nil
	if For("one") == nil || asked != 2 {
		t.Errorf("a session in use was asked for again (%d)", asked)
	}
}

func TestContested(t *testing.T) {
	register(t, "one", nil, "https://one.example", "https://shared.example")
	register(t, "two", nil, "https://shared.example")
	for address, want := range map[string]bool{"https://shared.example/x": true, "https://one.example": false, "https://other.example": false, "one": false} {
		if Contested(address) != want {
			t.Errorf("%s: want %v", address, want)
		}
	}
}

func TestAFixedConfigGivesUpItsAddress(t *testing.T) {
	const shared = "https://shared.example"
	register(t, "wrong", nil, shared)
	register(t, "owner", nil, shared)
	if !Contested(shared) || For(shared) != nil {
		t.Fatal("two projects name it, and one is answered for")
	}
	register(t, "wrong", nil, "https://own.example")
	if p := For(shared); Contested(shared) || p == nil || p.(fake).name != "owner" {
		t.Errorf("after the fix the address answers %v", p)
	}
	register(t, "wrong", nil, shared)
	if !Contested(shared) {
		t.Error("named by two again, and not contested")
	}
	Release("wrong")
	if Contested(shared) || For("wrong") == nil {
		t.Error("a released project still holds the address, or lost its session")
	}
}
