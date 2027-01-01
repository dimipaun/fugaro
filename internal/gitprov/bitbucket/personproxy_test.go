package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/dimipaun/fugaro/internal/googlecred"
)

// Fixtures are built at run time: no literal here is or looks like a credential.

type seenCall struct {
	path string
	hdr  http.Header
}

func personProxyServer(t *testing.T) (*httptest.Server, func() []seenCall) {
	t.Helper()
	var mu sync.Mutex
	var seen []seenCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, seenCall{r.URL.Path, r.Header.Clone()})
		mu.Unlock()
		if strings.Contains(r.URL.Path, "/src/") {
			_, _ = w.Write([]byte("name: x\n"))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []seenCall { mu.Lock(); defer mu.Unlock(); return append([]seenCall(nil), seen...) }
}

func TestPersonProxyClientSendsIDTokenOnly(t *testing.T) {
	srv, calls := personProxyServer(t)
	id := strings.Repeat("i", 12)
	p, err := PersonProxy(srv.URL, "ws", "repo", func(context.Context) (string, error) { return id, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 40)
	if _, err := p.Contents(context.Background(), "fugaro.yaml", hash); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) == 0 {
		t.Fatal("no call reached the service")
	}
	for _, c := range got {
		if !strings.HasPrefix(c.path, "/v1/bitbucket/proxy/2.0/repositories/ws/repo/") {
			t.Errorf("call to %s, want the proxy prefix", c.path)
		}
		if c.hdr.Get("Authorization") != "Bearer "+id || c.hdr.Get(googlecred.PersonHeader) != id || c.hdr.Get(personProxyMark) != "1" {
			t.Errorf("call to %s carries the wrong identity headers", c.path)
		}
	}
}

func TestPersonProxyClientReadsContents(t *testing.T) {
	srv, _ := personProxyServer(t)
	p, err := PersonProxy(srv.URL, "ws", "repo", func(context.Context) (string, error) { return "tok", nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.Contents(context.Background(), "fugaro.yaml", strings.Repeat("b", 40))
	if err != nil || string(data) != "name: x\n" {
		t.Fatalf("Contents = %q, %v", data, err)
	}
}

func TestPersonProxyClientRefusals(t *testing.T) {
	id := func(context.Context) (string, error) { return "tok", nil }
	if _, err := PersonProxy("http://example.com", "ws", "repo", id, nil); err == nil {
		t.Error("a plain-http remote service URL was accepted")
	}
	if _, err := PersonProxy("https://svc.example.com", "ws", "repo", nil, nil); !errors.Is(err, ErrServiceReadIdentity) {
		t.Errorf("no identity: %v", err)
	}
	srv, calls := personProxyServer(t)
	p, _ := PersonProxy(srv.URL, "ws", "repo", func(context.Context) (string, error) { return "bad token", nil }, nil)
	if _, err := p.Contents(context.Background(), "a", strings.Repeat("c", 40)); err == nil || len(calls()) != 0 {
		t.Errorf("a malformed identity reached the service: %v", err)
	}
}

// TestCommentsSkipsUserUnderPersonProxy: the proxy refuses GET /user for a
// person, so Comments must not ask for it.
func TestCommentsSkipsUserUnderPersonProxy(t *testing.T) {
	srv, calls := personProxyServer(t)
	p, err := PersonProxy(srv.URL, "ws", "repo", func(context.Context) (string, error) { return "tok", nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Comments(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for _, c := range calls() {
		if strings.HasSuffix(c.path, "/user") {
			t.Errorf("Comments called %s", c.path)
		}
	}
}

func TestPersonProxyRefusesNextOnAnotherHost(t *testing.T) {
	var foreign atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { foreign.Add(1) }))
	t.Cleanup(other.Close)
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"values":[],"next":"` + other.URL + `/2.0/repositories/ws/repo/pullrequests/3/comments?page=2"}`))
	}))
	t.Cleanup(svc.Close)
	p, err := PersonProxy(svc.URL, "ws", "repo", func(context.Context) (string, error) { return "id-token", nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Comments(context.Background(), 3)
	if err == nil || !strings.Contains(err.Error(), "paging left the API host") {
		t.Fatalf("Comments = %v, want a refusal to leave the API host", err)
	}
	if n := foreign.Load(); n != 0 {
		t.Fatalf("%d requests reached the other host", n)
	}
}
