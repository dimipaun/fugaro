package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

const otherSHA = "c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9b8c7d6"

// treeServer serves one tree listing and the blobs by object id, in any
// order, which a parallel read needs and the ordered replay cannot give. The
// second result reports the most blob reads seen in flight at once.
func treeServer(t *testing.T, listing string, blobs map[string][]byte) (*Provider, *atomic.Int32) {
	t.Helper()
	var inflight, peak atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/acme/web/installation":
			fmt.Fprint(w, `{"id": 777}`)
		case r.URL.Path == "/app/installations/777/access_tokens":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token": %q, "expires_at": "2026-09-27T11:00:00Z"}`, fixtureToken(t))
		case strings.Contains(r.URL.Path, "/git/trees/"):
			fmt.Fprint(w, listing)
		case strings.Contains(r.URL.Path, "/git/blobs/"):
			n := inflight.Add(1)
			defer inflight.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			data, ok := blobs[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
			if !ok {
				http.Error(w, "no such blob", http.StatusNotFound)
				return
			}
			fmt.Fprint(w, blobReply(data))
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	p, err := New(Options{Owner: "acme", Repo: "web", AppID: "1234", PrivateKey: key(t), BaseURL: srv.URL,
		Now: func() time.Time { return time.Date(2026, 9, 27, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return p, &peak
}

func manyBlobs(n int) (string, map[string][]byte) {
	var entries []string
	blobs := map[string][]byte{}
	for i := 0; i < n; i++ {
		sha := fmt.Sprintf("%040x", i+1)
		blobs[sha] = []byte(fmt.Sprintf("file %d\n", i))
		entries = append(entries, treeEntryJSONSHA(fmt.Sprintf("ci/f%02d", i), "blob", len(blobs[sha]), sha))
	}
	return treeListing(false, entries...), blobs
}

// TestGithubTreeReadsInParallel: more than one blob read is in flight, never
// more than eight, and the files come back in the listing's order.
func TestGithubTreeReadsInParallel(t *testing.T) {
	listing, blobs := manyBlobs(20)
	p, peak := treeServer(t, listing, blobs)
	files, err := p.Tree(context.Background(), "ci", commitSHA, gitprov.TreeLimit{MaxFiles: 100, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got < 2 || got > 8 {
		t.Errorf("most reads in flight = %d, want 2..8", got)
	}
	for i, f := range files {
		if f.Path != fmt.Sprintf("f%02d", i) || string(f.Data) != fmt.Sprintf("file %d\n", i) {
			t.Fatalf("file %d = %q %q, want it in the listing's order", i, f.Path, f.Data)
		}
	}
	if len(files) != 20 {
		t.Fatalf("%d files, want 20", len(files))
	}
}

// TestTreeCallsProgress: Progress is called once per file, serialized, ending
// at the total.
func TestTreeCallsProgress(t *testing.T) {
	listing, blobs := manyBlobs(10)
	p, _ := treeServer(t, listing, blobs)
	var mu sync.Mutex
	var seen []int
	lim := gitprov.TreeLimit{MaxFiles: 100, MaxBytes: 1 << 20, Progress: func(done, total int) {
		mu.Lock()
		defer mu.Unlock()
		if total != 10 {
			t.Errorf("total = %d, want 10", total)
		}
		seen = append(seen, done)
	}}
	if _, err := p.Tree(context.Background(), "ci", commitSHA, lim); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(seen)
	if string(b) != "[1,2,3,4,5,6,7,8,9,10]" {
		t.Errorf("progress = %s", b)
	}
}
