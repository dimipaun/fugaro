package cli

//fugaro:labels followups

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
)

func TestServiceReadsUseThePersonProxy(t *testing.T) {
	setReviewReadIdentity(t)
	var mu sync.Mutex
	var paths []string
	var hdr http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths, hdr = append(paths, r.URL.Path), r.Header.Clone()
		mu.Unlock()
		_, _ = w.Write([]byte("name: x\n"))
	}))
	t.Cleanup(srv.Close)

	p, err := serviceReadProvider(t.Context(), reviewHeadEnv(t, srv.URL), gitprov.KindBitbucket, "acme/sandbox", reviewHeadRead)
	if err != nil {
		t.Fatal(err)
	}
	bp, ok := p.(*bitbucket.Provider)
	if !ok {
		t.Fatalf("provider is %T, want the Bitbucket provider", p)
	}
	if _, err := bp.Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 {
		t.Fatal("no call reached the service")
	}
	for _, path := range paths {
		if !strings.HasPrefix(path, "/v1/bitbucket/proxy/2.0/repositories/acme/sandbox/") {
			t.Errorf("call to %s, want the person proxy", path)
		}
	}
	if hdr.Get("X-Fugaro-Person-Proxy") != "1" || hdr.Get("Authorization") != "Bearer "+reviewHeadPersonToken {
		t.Error("the call is not the person's own, marked as a proxy read")
	}
}

func TestServiceReadsServiceDownOneLine(t *testing.T) {
	setReviewReadIdentity(t)
	for name, status := range map[string]int{"unreachable": 0, "unavailable": http.StatusServiceUnavailable} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			url := srv.URL
			if status == 0 {
				srv.Close()
			} else {
				t.Cleanup(srv.Close)
			}
			p, err := serviceReadProvider(t.Context(), reviewHeadEnv(t, url), gitprov.KindBitbucket, "acme/sandbox", reviewHeadRead)
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.(*bitbucket.Provider).Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40))
			if err == nil {
				t.Fatal("a read with no service succeeded")
			}
			msg := err.Error()
			if strings.Contains(msg, "\n") || !strings.Contains(msg, "fugaro doctor") {
				t.Errorf("error %q is not one line naming fugaro doctor", msg)
			}
		})
	}
}

func TestServiceReadsShortLines(t *testing.T) {
	setReviewReadIdentity(t)
	for name, status := range map[string]int{"unreachable": 0, "refused": http.StatusForbidden} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			url := srv.URL
			if status == 0 {
				srv.Close()
			} else {
				t.Cleanup(srv.Close)
			}
			p, err := serviceReadProvider(t.Context(), reviewHeadEnv(t, url), gitprov.KindBitbucket, "acme/sandbox", reviewHeadRead)
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.(*bitbucket.Provider).Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40))
			err = serviceReadShort(err)
			if err == nil || len(err.Error()) >= 140 || strings.Contains(err.Error(), "/v1/") {
				t.Errorf("read error %v is not one short line", err)
			}
		})
	}
}
