package runner

//fugaro:labels core

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// lazyServed is a served-verify run with one lazy cache entry naming the shard
// app-a; every restore waits delay and is recorded in restored.
func lazyServed(t *testing.T, test string, delay time.Duration, timeoutS int) (f *servedFixture, restored *[]string) {
	t.Helper()
	f = newServed(t, test, verify.Shard{Name: "app-a", Run: []string{test}})
	f.r.verifySettings.TimeoutS = timeoutS
	f.r.wf.Timeouts.Verify.Duration = time.Duration(timeoutS) * time.Second
	f.r.wf.Timeouts.Total.Duration = time.Hour
	f.r.wf.Commands.Shards = []config.Shard{{Name: "app-a"}}
	f.r.wf.Cache = []config.CacheEntry{{Key: []string{"README.md"}, Paths: []string{"deps"}, Shards: []string{"app-a"}}}
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	f.r.d.Bucket, f.r.d.WorkDir, f.r.d.BaseImage = blobx.Wrap(b), f.repo, "base@sha256:abc"
	f.r.d.Store = runstore.Open(b, "acme-app", "rid")
	f.r.d.Env, f.r.d.Now = []string{"HOME=" + f.repo}, time.Now
	f.r.env = []string{"PATH=/usr/bin:/bin", "HOME=" + f.repo}
	f.r.rec = &runstore.Record{Workflow: "w"}
	got := []string{}
	prev := restoreCache
	restoreCache = func(_ context.Context, _ *cache.Store, key string, _ []cache.Root) (bool, error) {
		time.Sleep(delay)
		got = append(got, key)
		return true, nil
	}
	t.Cleanup(func() { restoreCache = prev })
	f.r.restoreCaches(context.Background())
	return f, &got
}

func TestServedVerifyRestoresLazily(t *testing.T) {
	f, restored := lazyServed(t, "true", 0, 60)
	resp, err := f.ask(verify.Request{Kind: verify.KindTest})
	if err != nil || !resp.Passed {
		t.Fatalf("resp %+v, err %v", resp, err)
	}
	if len(*restored) != 1 {
		t.Fatalf("restored %v, want one lazy restore", *restored)
	}
}

func TestFinalVerifyRestoresLazily(t *testing.T) {
	f, restored := lazyServed(t, "true", 0, 60)
	f.r.finalVerify(context.Background())
	if len(*restored) != 1 {
		t.Fatalf("restored %v, want one lazy restore", *restored)
	}
}

func TestLazyRestoreNotChargedToVerify(t *testing.T) {
	f, restored := lazyServed(t, "true", 1500*time.Millisecond, 1)
	resp, err := f.ask(verify.Request{Kind: verify.KindTest})
	if err != nil || !resp.Passed || len(*restored) != 1 {
		t.Fatalf("resp %+v, err %v, restored %v: a restore longer than timeouts.verify cost the verify", resp, err, *restored)
	}
}

func TestFinalVerifyLazyRestoreNotCharged(t *testing.T) {
	f, restored := lazyServed(t, "true", 1500*time.Millisecond, 1)
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if len(*restored) != 1 || len(recs) != 1 || !recs[0].Passed {
		t.Fatalf("records %+v, restored %v: the restore cost the final verify", recs, *restored)
	}
}

func TestFinalVerifyTimeoutStillRetries(t *testing.T) {
	f, _ := lazyServed(t, "sleep 5", 1200*time.Millisecond, 1)
	f.r.finalVerify(context.Background())
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 2 || !recs[0].TimedOut || !recs[1].TimedOut {
		t.Fatalf("records %+v, want two timed-out attempts", recs)
	}
}

// TestEveryRunnerVerifyCallsTheHook fails on a verify.Run call in a function
// that never sets BeforeShards, so a new call path cannot skip the lazy restore.
func TestEveryRunnerVerifyCallsTheHook(t *testing.T) {
	everyRunnerVerifyHas(t, "BeforeShards")
}

// everyRunnerVerifyHas fails on each function of the package that calls
// verify.Run and does not name want.
func everyRunnerVerifyHas(t *testing.T, want string) {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			calls := false
			ast.Inspect(fn.Body, func(x ast.Node) bool {
				if c, ok := x.(*ast.CallExpr); ok {
					if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Run" {
						if id, ok := s.X.(*ast.Ident); ok && id.Name == "verify" {
							calls = true
						}
					}
				}
				return true
			})
			if !calls {
				continue
			}
			n++
			if !strings.Contains(string(src[fset.Position(fn.Pos()).Offset:fset.Position(fn.End()).Offset]), want) {
				t.Errorf("%s: %s calls verify.Run and has no %s", name, fn.Name.Name, want)
			}
		}
	}
	if n < 4 {
		t.Fatalf("found %d verify.Run callers, want at least 4: the scan is broken", n)
	}
}
