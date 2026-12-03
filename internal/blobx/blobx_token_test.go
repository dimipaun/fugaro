package blobx_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// oauth2TokenSource is a token source presenting a fixed token: what the run's
// own storage token is, as far as the bucket's client can tell.
func oauth2TokenSource(token string) oauth2.TokenSource {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
}

// tokenServer is a stand-in for GCS that records what each request presented
// in Authorization, so a test can say which credential a bucket was opened
// with.
type tokenServer struct {
	srv *httptest.Server

	mu    sync.Mutex
	auths []string
}

func newTokenServer(t *testing.T) *tokenServer {
	t.Helper()
	ts := &tokenServer{}
	ts.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.auths = append(ts.auths, r.Header.Get("Authorization"))
		ts.mu.Unlock()
		// A body the client can decode as an object, so a read completes.
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"name": "obj", "bucket": "b", "size": "0"}`)
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *tokenServer) presented() []string {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]string(nil), ts.auths...)
}

// TestBucketOnRunToken is RS4's acceptance for the bucket: on a profile job
// the bucket is opened on the run's own storage token, and the job's own
// credentials open nothing.
//
// Mutation (run, restore): have OpenOnToken fall back to blob.Open (the job's
// default credentials) when building its client, and this test fails: the
// requests carry no bearer, or one the job's ADC minted.
func TestBucketOnRunToken(t *testing.T) {
	ts := newTokenServer(t)
	t.Setenv("STORAGE_EMULATOR_HOST", "")

	src := oauth2TokenSource("run-token-abc")
	ctx := context.Background()
	b, err := blobx.OpenOnToken(ctx, "gs://runs", src, option.WithEndpoint(ts.srv.URL+"/storage/v1/"))
	if err != nil {
		t.Fatalf("OpenOnToken: %v", err)
	}
	defer b.Close()
	b.GCSName = "runs"
	if _, err := b.Create(ctx, "probe", []byte("x"), "text/plain"); err != nil {
		t.Fatalf("write on the run's token: %v", err)
	}
	presented := ts.presented()
	if len(presented) == 0 {
		t.Fatal("the bucket made no request")
	}
	for _, a := range presented {
		if a != "Bearer run-token-abc" {
			t.Fatalf("a request presented %q, want the run's own storage token", a)
		}
	}
}

// TestRunTokenRefresh: the run's storage token is refreshed before it
// expires, and the same one is presented while it has life left.
//
// Mutation (run, restore): drop the margin check in runTokenSource.Token (or
// cache the token forever), and this test fails: the second call fetches
// again, or the third presents a token that was already expired.
func TestRunTokenRefresh(t *testing.T) {
	var mu sync.Mutex
	fetches := 0
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fetch := func(context.Context) (string, time.Time, error) {
		mu.Lock()
		defer mu.Unlock()
		fetches++
		return fmt.Sprintf("token-%d", fetches), now.Add(10 * time.Minute), nil
	}
	src := blobx.RunTokenSourceAt(context.Background(), fetch, func() time.Time { return now })

	first, err := src.Token()
	if err != nil {
		t.Fatalf("first Token(): %v", err)
	}
	if first.AccessToken != "token-1" {
		t.Fatalf("first token = %q", first.AccessToken)
	}
	// Still well inside its life: the same token, and no second fetch.
	now = now.Add(time.Minute)
	again, err := src.Token()
	if err != nil {
		t.Fatalf("second Token(): %v", err)
	}
	if again.AccessToken != "token-1" {
		t.Fatalf("second token = %q, want the cached one", again.AccessToken)
	}
	mu.Lock()
	got := fetches
	mu.Unlock()
	if got != 1 {
		t.Fatalf("fetches = %d, want 1: a token with life left must not be replaced", got)
	}
	// Inside the margin of its expiry: a fresh one, before the old one dies.
	now = now.Add(9 * time.Minute)
	third, err := src.Token()
	if err != nil {
		t.Fatalf("third Token(): %v", err)
	}
	if third.AccessToken != "token-2" {
		t.Fatalf("third token = %q, want the refreshed one", third.AccessToken)
	}
	if !third.Expiry.After(now) {
		t.Fatalf("the refreshed token expires at %s, which is not after now", third.Expiry)
	}
}

// TestBucketInvalidateTokenRefetches: a bucket opened on the run's own token
// drops its cached one on InvalidateToken, so the write a refused token failed
// is retried on a fresh token instead of presenting the same refused one
// again. A bucket that holds no token of its own is unaffected.
//
// Mutation (run, restore): have InvalidateToken do nothing, and this test
// fails: the second write presents the first token again.
func TestBucketInvalidateTokenRefetches(t *testing.T) {
	ts := newTokenServer(t)
	t.Setenv("STORAGE_EMULATOR_HOST", "")

	var mu sync.Mutex
	fetches := 0
	fetch := func(context.Context) (string, time.Time, error) {
		mu.Lock()
		defer mu.Unlock()
		fetches++
		return fmt.Sprintf("token-%d", fetches), time.Now().Add(30 * time.Minute), nil
	}
	ctx := context.Background()
	b, err := blobx.OpenOnToken(ctx, "gs://runs", blobx.RunTokenSource(ctx, fetch), option.WithEndpoint(ts.srv.URL+"/storage/v1/"))
	if err != nil {
		t.Fatalf("OpenOnToken: %v", err)
	}
	defer b.Close()
	b.GCSName = "runs"

	if _, err := b.Create(ctx, "probe", []byte("x"), "text/plain"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	b.InvalidateToken()
	if _, err := b.Create(ctx, "probe", []byte("x"), "text/plain"); err != nil {
		t.Fatalf("write after the retry: %v", err)
	}
	presented := ts.presented()
	if len(presented) == 0 {
		t.Fatal("the bucket made no request")
	}
	last := presented[len(presented)-1]
	if last != "Bearer token-2" {
		t.Fatalf("the write after InvalidateToken presented %q, want the freshly fetched token", last)
	}

	// A bucket opened on a token source that is not the run's own has no
	// cached token to drop, and asking it is harmless.
	s, err := blobx.OpenOnToken(ctx, "gs://runs", oauth2TokenSource("static"), option.WithEndpoint(ts.srv.URL+"/storage/v1/"))
	if err != nil {
		t.Fatalf("OpenOnToken on a static token: %v", err)
	}
	defer s.Close()
	s.InvalidateToken()
}

// TestOpenOnTokenRefusesOtherSchemes: the run's storage token reaches a gs://
// bucket, and a caller that asked to open a local one with it is refused
// rather than handed a bucket with no credential at all.
func TestOpenOnTokenRefusesOtherSchemes(t *testing.T) {
	ctx := context.Background()
	for _, url := range []string{"file:///tmp/runs", "mem://runs"} {
		if _, err := blobx.OpenOnToken(ctx, url, oauth2TokenSource("t")); err == nil || !strings.Contains(err.Error(), "gs://") {
			t.Fatalf("OpenOnToken(%q) = %v, want a refusal naming gs://", url, err)
		}
	}
}
