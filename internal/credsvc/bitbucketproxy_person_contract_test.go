package credsvc

// Every Bitbucket read a person makes, driven through the real client and the
// real handler, and each request it sent held to the proxy's own rules. The
// answers are Bitbucket's shapes, built here; no literal is a credential.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type personSent struct {
	method, path string
	query        url.Values
}

type personRecorder struct {
	mu   sync.Mutex
	sent []personSent
}

func (r *personRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.sent = append(r.sent, personSent{req.Method, req.URL.EscapedPath(), req.URL.Query()})
	r.mu.Unlock()
	return http.DefaultTransport.RoundTrip(req)
}

func (r *personRecorder) take() []personSent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.sent
	r.sent = nil
	return out
}

func TestPersonProxyContractEveryClientShape(t *testing.T) {
	s, up, _ := personProxySvc(t)
	repoPath := "/2.0/repositories/" + testBitbucketRepo
	commit := strings.Repeat("c", 40)
	jsonAnswer := func(body string) proxyAnswer {
		return proxyAnswer{header: http.Header{"Content-Type": {"application/json"}}, body: []byte(body)}
	}
	up.mu.Lock()
	up.answer = func(r *http.Request) proxyAnswer {
		p := r.URL.Path
		switch {
		case p == repoPath:
			return jsonAnswer(`{"is_private":true,"mainbranch":{"name":"master"}}`)
		case strings.HasSuffix(p, "/refs/branches"):
			name := strings.Trim(strings.TrimPrefix(r.URL.Query().Get("q"), "name="), `"`)
			if name == "gone" {
				return jsonAnswer(`{"values":[]}`)
			}
			return jsonAnswer(`{"values":[{"name":"` + name + `","target":{"hash":"` + commit + `"}}]}`)
		case strings.Contains(p, "/commit/"):
			return jsonAnswer(`{"hash":"` + commit + `"}`)
		case strings.HasSuffix(p, "/src/master/paged/") && r.URL.Query().Get("page") == "":
			return jsonAnswer(`{"values":[{"path":"paged/a","type":"commit_file","size":4}],"next":"https://api.bitbucket.org/2.0/repositories/` + testBitbucketRepo + `/src/master/paged/?pagelen=100&max_depth=100&page=2"}`)
		case strings.HasSuffix(p, "/src/master/paged/"):
			return jsonAnswer(`{"values":[{"path":"paged/b","type":"commit_file","size":4}]}`)
		case strings.Contains(p, "/src/") && strings.HasSuffix(p, "/docs/"):
			return jsonAnswer(`{"values":[{"path":"docs/a.md","type":"commit_file","size":4}]}`)
		case strings.Contains(p, "/src/") && strings.HasSuffix(p, "/"):
			return jsonAnswer(`{"values":[{"path":"fugaro.yaml","type":"commit_file","size":4},{"path":"docs","type":"commit_directory"}]}`)
		case strings.HasSuffix(p, "/missing.yaml"), strings.Contains(p, "/src/gone/"):
			return proxyAnswer{status: http.StatusNotFound}
		case strings.Contains(p, "/src/"):
			return proxyAnswer{header: http.Header{"Content-Type": {"text/plain"}}, body: []byte("data")}
		case strings.HasSuffix(p, "/pullrequests"):
			return jsonAnswer(`{"values":[{"id":3,"created_on":"2026-01-02T03:04:05Z"},{"id":2,"created_on":"2026-01-01T03:04:05Z"}]}`)
		case strings.HasSuffix(p, "/pullrequests/3"):
			return jsonAnswer(`{"id":3,"state":"OPEN","title":"t","source":{"branch":{"name":"b"}},"destination":{"branch":{"name":"master"}}}`)
		case strings.HasSuffix(p, "/pullrequests/3/comments") && r.URL.Query().Get("page") == "":
			return jsonAnswer(`{"values":[{"id":2,"content":{"raw":"a"},"user":{"uuid":"{u}"},"created_on":"2026-01-02T03:04:05Z"}],"next":"https://api.bitbucket.org/2.0/repositories/` + testBitbucketRepo + `/pullrequests/3/comments?pagelen=100&page=2"}`)
		case strings.HasSuffix(p, "/pullrequests/3/comments"):
			return jsonAnswer(`{"values":[{"id":1,"content":{"raw":"hi"},"user":{"uuid":"{u}"},"created_on":"2026-01-02T03:04:05Z"}]}`)
		}
		return proxyAnswer{status: http.StatusNotFound}
	}
	up.mu.Unlock()

	rec := &personRecorder{}
	owner, name, _ := strings.Cut(testBitbucketRepo, "/")
	tok := s.personToken(testPersonAccount)
	p, err := bitbucket.PersonProxy(s.http.URL, owner, name, func(context.Context) (string, error) { return tok, nil }, &http.Client{Transport: rec})
	if err != nil {
		t.Fatalf("PersonProxy: %v", err)
	}
	ctx := context.Background()
	limit := gitprov.TreeLimit{MaxFiles: 10, MaxBytes: 1 << 20}
	block := &projectpolicy.BitbucketToken{AllowRepos: []string{testCanonical(t, testBitbucketRepo)}, Proxy: true}

	for _, tc := range []struct {
		name string
		call func() error
		want error
	}{
		{"Commit of the default branch", func() error { _, err := p.Commit(ctx, ""); return err }, nil},
		{"Commit of a branch", func() error { _, err := p.Commit(ctx, "master"); return err }, nil},
		{"Commit of a slashed branch", func() error { _, err := p.Commit(ctx, "task/ABC-1-x"); return err }, nil},
		{"Commit of a hash", func() error { _, err := p.Commit(ctx, commit); return err }, nil},
		{"Tree at the root", func() error { _, err := p.Tree(ctx, "", "master", limit); return err }, nil},
		{"Tree at a subdirectory", func() error { _, err := p.Tree(ctx, "docs", "master", limit); return err }, nil},
		{"Tree at a slashed branch", func() error { _, err := p.Tree(ctx, "docs", "task/ABC-1-x", limit); return err }, nil},
		{"Tree across pages", func() error { _, err := p.Tree(ctx, "paged", "master", limit); return err }, nil},
		{"Contents hit", func() error { _, err := p.Contents(ctx, "fugaro.yaml", "master"); return err }, nil},
		{"Contents at the default branch", func() error { _, err := p.Contents(ctx, "fugaro.yaml", ""); return err }, nil},
		{"Contents file 404", func() error { _, err := p.Contents(ctx, "missing.yaml", "master"); return err }, bitbucket.ErrFileNotFound},
		{"Contents ref 404", func() error { _, err := p.Contents(ctx, "fugaro.yaml", "gone"); return err }, bitbucket.ErrRefNotFound},
		{"PullRequestByBranch", func() error { _, _, err := p.PullRequestByBranch(ctx, "b"); return err }, nil},
		{"Comments", func() error { _, err := p.Comments(ctx, 3); return err }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec.take()
			err := tc.call()
			if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("the read answered %v, want %v", err, tc.want)
			}
			sent := rec.take()
			if len(sent) == 0 {
				t.Fatal("the read sent no request")
			}
			for _, r := range sent {
				req, cerr := classifyProxy(mustRequest(t, r))
				if cerr != nil {
					t.Errorf("%s %s?%s is refused by Classify: %v", r.method, r.path, r.query.Encode(), cerr)
					continue
				}
				if v := gitproxy.Decide(req, gitproxy.Identity{Person: true, ReadOnly: true}, testCanonical(t, testBitbucketRepo), block); !v.Allow {
					t.Errorf("%s %s?%s (call %s) is refused by Decide: %s", r.method, r.path, r.query.Encode(), req.Call, v.Reason)
				}
			}
		})
	}
}

func mustRequest(t *testing.T, r personSent) *http.Request {
	t.Helper()
	req, err := http.NewRequest(r.method, r.path+"?"+r.query.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
