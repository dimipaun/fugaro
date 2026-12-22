package bitbucket

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// parallelTree routes a listing of n files whose bodies are body(i) and whose
// listed size is size(i).
func parallelTree(f *commitsServer, n int, size func(int) int, body func(int) string) {
	var entries []string
	for i := 0; i < n; i++ {
		p := fmt.Sprintf("ci/f%02d", i)
		entries = append(entries, fmt.Sprintf(`{"path": %q, "type": "commit_file", "size": %d}`, p, size(i)))
		f.routes[srcBase+p] = commitsReply{status: 200, ctype: "application/octet-stream", body: body(i)}
	}
	f.routes[srcBase+"ci/?pagelen=100&max_depth=100"] = commitsReply{status: 200, ctype: "application/json",
		body: `{"values": [` + strings.Join(entries, ",") + `]}`}
}

// TestBitbucketTreeReadsInParallel: more than one file read is in flight,
// never more than eight, and the files keep the listing's order.
func TestBitbucketTreeReadsInParallel(t *testing.T) {
	f := newCommitsServer(t)
	f.delay = 20 * time.Millisecond
	body := func(i int) string { return fmt.Sprintf("file %d\n", i) }
	parallelTree(f, 20, func(i int) int { return len(body(i)) }, body)
	files, err := f.provider(t).Tree(ctx, "ci", commitSHA, gitprov.TreeLimit{MaxFiles: 100, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if f.peak < 2 || f.peak > 8 {
		t.Errorf("most reads in flight = %d, want 2..8", f.peak)
	}
	if len(files) != 20 {
		t.Fatalf("%d files, want 20", len(files))
	}
	for i, g := range files {
		if g.Path != fmt.Sprintf("f%02d", i) || string(g.Data) != body(i) {
			t.Fatalf("file %d = %q %q, want it in the listing's order", i, g.Path, g.Data)
		}
	}
}

// TestBitbucketTreeParallelKeepsTheByteCeiling: a listing that understates
// every size still ends the read at the ceiling, and the files after the
// overrun are not all fetched.
func TestBitbucketTreeParallelKeepsTheByteCeiling(t *testing.T) {
	f := newCommitsServer(t)
	f.delay = 5 * time.Millisecond
	parallelTree(f, 40, func(int) int { return 1 }, func(int) string { return strings.Repeat("x", 100) })
	_, err := f.provider(t).Tree(ctx, "ci", commitSHA, gitprov.TreeLimit{MaxFiles: 100, MaxBytes: 150})
	if err == nil || !strings.Contains(err.Error(), gitprov.ErrTreeTooLarge.Error()) {
		t.Fatalf("Tree = %v, want %v", err, gitprov.ErrTreeTooLarge)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seen) > 1+1+8+8 { // the listing, the ref, and at most two rounds of reads
		t.Errorf("%d requests, want the overrun to stop the rest", len(f.seen))
	}
}

// TestBitbucketTreeParallelNamesTheFailingFile: the first failure names its
// file and ends the read.
func TestBitbucketTreeParallelNamesTheFailingFile(t *testing.T) {
	f := newCommitsServer(t)
	parallelTree(f, 12, func(int) int { return 3 }, func(int) string { return "abc" })
	delete(f.routes, srcBase+"ci/f05")
	_, err := f.provider(t).Tree(ctx, "ci", commitSHA, gitprov.TreeLimit{MaxFiles: 100, MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "ci/f05") {
		t.Fatalf("Tree error = %v, want it to name ci/f05", err)
	}
}

type countingTransport struct {
	rt   http.RoundTripper
	read *int64
}

func (c countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.rt.RoundTrip(r)
	if err == nil && strings.HasSuffix(r.URL.Path, "/ci/f01") {
		resp.Body = countingBody{resp.Body, c.read}
	}
	return resp, err
}

type countingBody struct {
	io.ReadCloser
	n *int64
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	atomic.AddInt64(b.n, int64(n))
	return n, err
}

// TestBitbucketTreeParallelReadsNoMoreThanItsCap: a body far over the ceiling
// is read only up to its cap and one byte, counted at the client.
func TestBitbucketTreeParallelReadsNoMoreThanItsCap(t *testing.T) {
	f := newCommitsServer(t)
	// File 1's cap is 100 minus file 0's 90, whether or not file 0 has arrived;
	// the counter sees file 1's body alone.
	parallelTree(f, 2, func(i int) int { return []int{90, 1}[i] }, func(i int) string {
		return strings.Repeat("x", []int{90, 1 << 20}[i])
	})
	var read int64
	hc := f.srv.Client()
	hc.Transport = countingTransport{hc.Transport, &read}
	p, err := New(Options{Workspace: "acme", Slug: "web", Token: f.tok, BaseURL: f.srv.URL + "/2.0", HTTP: hc})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Tree(ctx, "ci", commitSHA, gitprov.TreeLimit{MaxFiles: 10, MaxBytes: 100})
	if !errors.Is(err, gitprov.ErrTreeTooLarge) {
		t.Fatalf("Tree = %v, want %v", err, gitprov.ErrTreeTooLarge)
	}
	if got := atomic.LoadInt64(&read); got > 10+1 {
		t.Errorf("the client read %d file bytes, want at most its cap of 10 and one", got)
	}
}
