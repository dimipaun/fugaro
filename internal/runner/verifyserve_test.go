package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// servedFixture is a run with a real checkout and a verify server whose freezer
// is a fake, so the tests run on every OS.
type servedFixture struct {
	r         *run
	repo      string
	socket    string
	mu        sync.Mutex
	events    []string
	freeze    func() error // runs inside the fake freeze, after it is logged
	resumeErr error        // what the fake resume reports
	stop      func()
}

func (f *servedFixture) log(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *servedFixture) seen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.events, ",")
}

// socketDir is a temp dir with a short path: a unix socket's is limited to 104
// bytes on macOS, and t.TempDir holds the test's name.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "vs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newServed(t *testing.T, test string, shards ...verify.Shard) *servedFixture {
	t.Helper()
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"README.md": "x\n"})
	parent := t.TempDir()
	repoDir := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repoDir)
	state := socketDir(t)
	if err := os.MkdirAll(filepath.Join(state, "verify"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo, err := gitops.Open(repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &servedFixture{repo: repoDir}
	var wf config.Workflow
	wf.Timeouts.Verify.Duration = time.Minute
	f.r = &run{
		d:              Deps{StateDir: state, Log: slog.New(slog.DiscardHandler), Local: true},
		repo:           repo,
		wf:             wf,
		budget:         Budget{Start: time.Now(), Total: time.Hour, Reserve: time.Minute, Now: time.Now},
		verifySettings: &verify.Settings{RepoDir: repoDir, Build: "true", Test: test, TimeoutS: 60, Shards: shards},
		freezeFn: func(pid int) (func() error, error) {
			f.log("freeze")
			if f.freeze != nil {
				if err := f.freeze(); err != nil {
					return nil, err
				}
			}
			return func() error { f.log("resume"); return f.resumeErr }, nil
		},
	}
	var req agent.Request
	f.stop = f.r.startVerifyServer(context.Background(), &req)
	t.Cleanup(f.stop)
	req.OnStart(4242)
	f.socket = strings.TrimPrefix(req.Env[len(req.Env)-1], verify.SocketEnv+"=")
	return f
}

func (f *servedFixture) ask(req verify.Request) (verify.Response, error) {
	return verify.RunRemote(context.Background(), f.socket, req)
}

func TestServedVerifyIsARunnerRecord(t *testing.T) {
	f := newServed(t, "echo served-output")
	resp, err := f.ask(verify.Request{Kind: verify.KindTest})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Passed || !strings.Contains(resp.Output, "served-output") || resp.Summary == "" {
		t.Fatalf("response = %+v", resp)
	}
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 1 || !recs[0].Runner || recs[0].Kind != verify.KindTest || !recs[0].Passed || !recs[0].CleanTree {
		t.Fatalf("held records = %+v", recs)
	}
}

func TestServedVerifyFreezesBeforeItReads(t *testing.T) {
	f := newServed(t, "true")
	// The agent is frozen mid-write: the tree is dirty from the freeze on, so
	// a record read before the freeze would call it clean.
	f.freeze = func() error { return os.WriteFile(filepath.Join(f.repo, "agent.txt"), []byte("x"), 0o644) }
	if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
		t.Fatal(err)
	}
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 1 || recs[0].CleanTree {
		t.Fatalf("a tree dirty at the freeze is stored clean: %+v", recs)
	}
	if got := f.seen(); got != "freeze,resume" {
		t.Fatalf("events = %s", got)
	}
}

func TestServedVerifyResumesOnError(t *testing.T) {
	f := newServed(t, "sleep 30")
	done := make(chan error, 1)
	go func() { _, err := f.ask(verify.Request{Kind: verify.KindTest}); done <- err }()
	waitFor(t, func() bool { return f.seen() == "freeze" })
	f.stop()
	if err := <-done; err == nil {
		t.Fatal("a cancelled verify answered without an error")
	}
	if got := f.seen(); got != "freeze,resume" {
		t.Fatalf("events = %s", got)
	}
	if n := len(f.r.runnerVerifyRecords()); n != 0 {
		t.Fatalf("a cancelled verify left %d records", n)
	}
}

func TestServedVerifyRunsNothingWhenTheFreezeFails(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	f := newServed(t, "touch "+marker)
	f.freeze = func() error { return errors.New("no ptrace here") }
	_, err := f.ask(verify.Request{Kind: verify.KindTest})
	if err == nil || strings.Contains(err.Error(), "\n") {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatal("the verify ran with the agent not frozen")
	}
	if n := len(f.r.runnerVerifyRecords()); n != 0 {
		t.Fatalf("%d records", n)
	}
}

func TestAnUnfencedStageGetsNoSocket(t *testing.T) {
	f := newServed(t, "true")
	var req agent.Request
	stop := f.r.serveVerify(context.Background(), "implement", &req)
	stop()
	if len(req.Env) != 0 || req.OnStart != nil {
		t.Fatalf("an unfenced stage was offered a socket: %v", req.Env)
	}
}

func TestServedVerifyRefusesWhatTheCLIRefuses(t *testing.T) {
	f := newServed(t, "true", verify.Shard{Name: "cli", Run: []string{"true"}})
	for _, c := range []struct {
		req  verify.Request
		want string
	}{
		{verify.Request{Kind: "bogus"}, `unknown verify kind "bogus" (want build, test or lint)`},
		{verify.Request{Kind: verify.KindBuild, Final: true}, "--final only applies to test"},
		{verify.Request{Kind: verify.KindTest, Final: true, Rerun: true}, "--final does not apply to --rerun-failed"},
		{verify.Request{Kind: verify.KindTest, Final: true, Shard: []string{"cli"}}, "--shard does not apply to --final"},
		{verify.Request{Kind: verify.KindTest, Rerun: true, Shard: []string{"cli"}}, "--shard does not apply to --rerun-failed"},
		{verify.Request{Kind: verify.KindTest, Shard: []string{"nope"}}, `unknown shard "nope"; this workflow has: cli`},
	} {
		if _, err := f.ask(c.req); err == nil || err.Error() != c.want {
			t.Errorf("%+v: err = %v, want %q", c.req, err, c.want)
		}
	}
	if got := f.seen(); got != "" {
		t.Fatalf("a refusal froze the agent: %s", got)
	}
}

func TestServedVerifyRefusesANestedRequest(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "env")
	f := newServed(t, "env > "+envFile)
	f.r.env = append(os.Environ(), verify.SocketEnv+"="+"/elsewhere")
	var nested error
	f.freeze = func() error {
		_, nested = f.ask(verify.Request{Kind: verify.KindBuild})
		return nil
	}
	if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
		t.Fatal(err)
	}
	if nested == nil || !strings.Contains(nested.Error(), "another verify is running") {
		t.Fatalf("nested request: %v", nested)
	}
	b, err := os.ReadFile(envFile)
	if err != nil || strings.Contains(string(b), verify.SocketEnv) {
		t.Fatalf("the served command saw the socket variable (err %v)", err)
	}
}

func TestServedVerifyMarksATreeThatChanged(t *testing.T) {
	f := newServed(t, "echo edited > edited.txt")
	if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
		t.Fatal(err)
	}
	recs := f.r.runnerVerifyRecords()
	if len(recs) != 1 || recs[0].CleanTree {
		t.Fatalf("a tree that changed under the verify is stored clean: %+v", recs)
	}
}

func TestServedFinalDoesNotMarkTheFinalVerify(t *testing.T) {
	f := newServed(t, "true")
	if _, err := f.ask(verify.Request{Kind: verify.KindTest, Final: true}); err != nil {
		t.Fatal(err)
	}
	if f.r.finalVerifyRan {
		t.Fatal("a served --final counted as the run's final verify")
	}
	if recs := f.r.runnerVerifyRecords(); len(recs) != 1 || recs[0].Scope != verify.ScopeRun {
		t.Fatalf("records = %+v", recs)
	}
}

func TestStageEndWaitsForAServedVerify(t *testing.T) {
	f := newServed(t, "sleep 30")
	go func() { _, _ = f.ask(verify.Request{Kind: verify.KindTest}) }()
	waitFor(t, func() bool { return f.seen() == "freeze" })
	f.stop()
	if got := f.seen(); got != "freeze,resume" {
		t.Fatalf("stop returned with the verify still running: %s", got)
	}
	if _, err := os.Stat(f.socket); err == nil {
		t.Fatal("the socket outlived the stage")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

func TestServedVerifyMarksAFreezeThatDidNotHold(t *testing.T) {
	f := newServed(t, "true")
	f.resumeErr = errors.New("the agent's processes ran during the freeze")
	if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
		t.Fatal(err)
	}
	if recs := f.r.runnerVerifyRecords(); len(recs) != 1 || recs[0].CleanTree {
		t.Fatalf("a freeze that did not hold is stored clean: %+v", recs)
	}
}
