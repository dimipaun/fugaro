package gcp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	iam "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
)

type fixedToken struct{}

func (fixedToken) Token() (*oauth2.Token, error) { return &oauth2.Token{AccessToken: "fixture"}, nil }

// answering answers the statuses in turn, then the last one for ever.
type answering struct {
	statuses []int
	seen     int
}

func (a *answering) RoundTrip(req *http.Request) (*http.Response, error) {
	s := a.statuses[min(a.seen, len(a.statuses)-1)]
	a.seen++
	return &http.Response{StatusCode: s, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
}

func TestRetryTransport(t *testing.T) {
	tries := len(briefBackoff) + 1
	for name, c := range map[string]struct {
		method   string
		statuses []int
		want     int
		seen     int
	}{
		"a brief 503":          {http.MethodGet, []int{503, 503, 200}, 200, 3},
		"429, 500, 502, 504":   {http.MethodGet, []int{429, 500, 502, 504, 200}, 200, 5},
		"an outage that stays": {http.MethodGet, []int{503}, 503, tries},
		"a refusal":            {http.MethodGet, []int{403}, 403, 1},
		"a write":              {http.MethodPost, []int{503, 200}, 503, 1},
	} {
		t.Run(name, func(t *testing.T) {
			slept := recordSleeps(t)
			base := &answering{statuses: c.statuses}
			req, _ := http.NewRequest(c.method, "https://x.invalid/", nil)
			resp, err := (&RetryTransport{Base: base}).RoundTrip(req)
			if err != nil || resp.StatusCode != c.want || base.seen != c.seen {
				t.Fatalf("got %v, %v after %d requests, want %d after %d", resp, err, base.seen, c.want, c.seen)
			}
			if len(*slept) != c.seen-1 {
				t.Errorf("waited %d times for %d requests", len(*slept), c.seen)
			}
		})
	}
}

func TestRetryTransportKeepsTheAnswerADeadlineWouldHide(t *testing.T) {
	slept := recordSleeps(t)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://x.invalid/", nil)
	resp, err := (&RetryTransport{Base: &answering{statuses: []int{503}}}).RoundTrip(req)
	if err != nil || resp.StatusCode != 503 || len(*slept) != 0 {
		t.Fatalf("got %v, %v after %d waits, want the 503 at once", resp, err, len(*slept))
	}
}

func TestRetryTransportStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://x.invalid/", nil)
	if _, err := (&RetryTransport{Base: &answering{statuses: []int{503}}}).RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
}

// A server that accepts and never answers, or stops inside its answer, ends the read
// at its deadline and is named, with which of the two it was. A write is left alone.
func TestRetryTransportEndsAReadNobodyAnswers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/body":
			_, _ = w.Write([]byte("{"))
			w.(http.Flusher).Flush()
		case "/moving":
			for r.Context().Err() == nil {
				_, _ = w.Write([]byte(" "))
				w.(http.Flusher).Flush()
				time.Sleep(5 * time.Millisecond)
			}
			return
		case "/write":
			time.Sleep(100 * time.Millisecond)
			return
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	hc := &http.Client{Transport: &RetryTransport{Timeout: 50 * time.Millisecond}}
	const silent, unfinished = " did not answer in 50ms", " started to answer but did not finish in 50ms"
	for _, c := range []struct{ method, path, want string }{
		{http.MethodGet, "/silent", silent},
		{http.MethodGet, "/body", unfinished},
		{http.MethodGet, "/moving", unfinished},
		{http.MethodPost, "/v1/projects/p:getIamPolicy", silent},
		{http.MethodPost, "/v1/projects/p:testIamPermissions", silent},
		{http.MethodPost, "/v2/entries:list", silent},
		{http.MethodPost, "/write", ""},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		req, _ := http.NewRequestWithContext(ctx, c.method, srv.URL+c.path, nil)
		resp, err := hc.Do(req)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
		cancel()
		if c.want == "" {
			if err != nil {
				t.Errorf("a write has the reads' deadline: %v", err)
			}
		} else if err == nil || !strings.HasSuffix(err.Error(), req.URL.Host+c.want) {
			t.Errorf("%s %s: err = %v, want the host and %q", c.method, c.path, err, c.want)
		}
	}
}

// The credentials and the quota project have to survive the wrapping.
func TestRetryReadsKeepsCredentialsAndQuotaProject(t *testing.T) {
	recordSleeps(t)
	var auth, quota string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		auth, quota = r.Header.Get("Authorization"), r.Header.Get("X-Goog-User-Project")
		_, _ = w.Write([]byte(`{"title":"t"}`))
	}))
	defer srv.Close()
	opts, err := RetryReads(t.Context(), false, option.WithTokenSource(fixedToken{}), option.WithQuotaProject("inst-proj"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := iam.NewService(t.Context(), append(opts, option.WithEndpoint(srv.URL))...)
	if err != nil {
		t.Fatal(err)
	}
	role, err := svc.Projects.Roles.Get("projects/p/roles/r").Do()
	if err != nil || role.Title != "t" {
		t.Fatalf("role = %v, %v", role, err)
	}
	if auth != "Bearer fixture" || quota != "inst-proj" {
		t.Errorf("Authorization = %q, quota project = %q", auth, quota)
	}
}
