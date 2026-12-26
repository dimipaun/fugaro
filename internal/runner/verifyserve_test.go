package runner

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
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
		rec:            &runstore.Record{},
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

// newCountedServed is a served fixture one clean commit past its frozen base,
// whose test command leaves a line in the file runs counts on each run.
func newCountedServed(t *testing.T) (f *servedFixture, runs func() int) {
	t.Helper()
	counter := filepath.Join(t.TempDir(), "runs")
	command := "echo ran >> " + counter
	f = newServed(t, command, verify.Shard{Name: "cli", Run: []string{command}})
	f.r.verifySettings.BaseSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	f.commit(t)
	return f, func() int {
		b, err := os.ReadFile(counter)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return strings.Count(string(b), "ran")
	}
}

func (f *servedFixture) commit(t *testing.T) {
	t.Helper()
	testutil.Git(t, f.repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "work")
}

func (f *servedFixture) mustPass(t *testing.T, req verify.Request) verify.Response {
	t.Helper()
	resp, err := f.ask(req)
	if err != nil || !resp.Passed {
		t.Fatalf("%+v: response = %+v, err = %v", req, resp, err)
	}
	return resp
}

func TestServedVerifyAnswersAtOnceOnAPassedCommit(t *testing.T) {
	for _, first := range []bool{false, true} {
		f, runs := newCountedServed(t)
		f.mustPass(t, verify.Request{Kind: verify.KindBuild})
		f.mustPass(t, verify.Request{Kind: verify.KindTest, Final: first})
		ran, events := runs(), f.seen()
		head := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
		want := "fugaro verify test: already passed on " + head[:7] + " (verify #2); not run again"
		for _, final := range []bool{false, true} {
			resp := f.mustPass(t, verify.Request{Kind: verify.KindTest, Final: final})
			if resp.Summary != want || resp.Output != "" {
				t.Errorf("first final %v, repeat final %v: response = %+v, want the line %q", first, final, resp, want)
			}
		}
		if got := runs(); got != ran {
			t.Errorf("the command ran %d times, want %d", got, ran)
		}
		if got := f.seen(); got != events {
			t.Errorf("the repeat froze the agent: %s", got)
		}
		if n := len(f.r.runnerVerifyRecords()); n != 2 {
			t.Errorf("%d records, want the build's and the first test's", n)
		}
		files, err := verify.Records(f.r.d.StateDir)
		if err != nil || len(files) != 2 {
			t.Errorf("%d record files (err %v), want 2", len(files), err)
		}
	}
}

func TestServedVerifyRunsOnAnUncleanTree(t *testing.T) {
	f, runs := newCountedServed(t)
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	ran := runs()
	if err := os.WriteFile(filepath.Join(f.repo, "wip.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	if runs() == ran {
		t.Fatal("uncommitted changes were answered from the commit's pass")
	}
}

func TestServedVerifyRunsAgainAfterAFailure(t *testing.T) {
	for name, failed := range map[string]verify.Record{
		"run":       {Scope: verify.ScopeRun},
		"since":     {Scope: verify.ScopeSince},
		"failed":    {Scope: verify.ScopeFailed},
		"picked":    {Scope: verify.ScopeSince, Picked: true},
		"selection": {Scope: verify.ScopeSince, TestSelection: &verify.RecordSelection{Selected: 1, Total: 2}},
	} {
		t.Run(name, func(t *testing.T) {
			f, runs := newCountedServed(t)
			f.mustPass(t, verify.Request{Kind: verify.KindTest})
			ran := runs()
			failed.N, failed.Kind, failed.CleanTree = 2, verify.KindTest, true
			failed.HeadSHA = strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
			f.r.noteRunnerVerify(failed, false)
			f.mustPass(t, verify.Request{Kind: verify.KindTest, Final: true})
			if runs() == ran {
				t.Fatal("the older pass was served over a newer failure")
			}
			ran = runs()
			f.mustPass(t, verify.Request{Kind: verify.KindTest})
			if runs() != ran {
				t.Fatal("a whole pass newer than the failure was not served")
			}
		})
	}
}

func TestServedVerifyRunsOnANewCommit(t *testing.T) {
	f, runs := newCountedServed(t)
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	ran := runs()
	f.commit(t)
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	if runs() == ran {
		t.Fatal("a new commit was answered from the pass before it")
	}
}

// TestServedVerifyRunsWhenTheCommitMoves: the agent is not frozen for the
// answer, so HEAD may move while the tree is read.
func TestServedVerifyRunsWhenTheCommitMoves(t *testing.T) {
	f, runs := newCountedServed(t)
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	ran := runs()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	move := filepath.Join(bin, "move")
	script := "#!/bin/sh\ncase \"$*\" in *'HEAD^{tree}'*) if [ -e '" + move + "' ]; then rm '" + move + "'; env -i '" + git + "' -C '" + f.repo +
		"' -c user.name=t -c user.email=t@example.com commit --quiet --allow-empty -m moved; fi ;; esac\nexec '" + git + "' \"$@\"\n"
	testutil.WriteFiles(t, bin, map[string]string{"git": script, "move": ""})
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	if _, err := os.Stat(move); err == nil {
		t.Fatal("the commit never moved")
	}
	if runs() == ran {
		t.Fatal("a commit that moved was answered from the pass before it")
	}
}

// inheritPass makes the pass of an earlier run on HEAD the fixture's one
// trusted record, and answers HEAD.
func (f *servedFixture) inheritPass(t *testing.T) string {
	t.Helper()
	head := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	v := chainRecord(4, verify.ScopeRun, head, chainBase(f.r.verifySettings.BaseSHA), true)
	v.Runner, v.FromRun = true, inheritOld
	f.r.inherited = []verify.Record{v}
	f.r.rec.InheritedVerify = &runstore.InheritedVerify{RunID: inheritOld, N: v.N, HeadSHA: head}
	return head
}

func TestServedVerifyNamesTheInheritedRun(t *testing.T) {
	f, runs := newCountedServed(t)
	head := f.inheritPass(t)
	want := "fugaro verify test: already passed on " + head[:7] + " (from run aa01); not run again"
	for _, final := range []bool{false, true} {
		if resp := f.mustPass(t, verify.Request{Kind: verify.KindTest, Final: final}); resp.Summary != want {
			t.Errorf("final %v: summary = %q, want %q", final, resp.Summary, want)
		}
	}
	if n := runs(); n != 0 || f.seen() != "" || len(f.r.runnerVerifyRecords()) != 0 {
		t.Errorf("%d runs, events %q, records %+v; want none", n, f.seen(), f.r.runnerVerifyRecords())
	}
}

// TestServedVerifyRunsOverAnInheritedPass: what an inherited pass never answers for.
func TestServedVerifyRunsOverAnInheritedPass(t *testing.T) {
	test := verify.Request{Kind: verify.KindTest}
	for name, tc := range map[string]struct {
		prep func(t *testing.T, f *servedFixture)
		req  verify.Request
	}{
		"an unclean tree": {prep: func(t *testing.T, f *servedFixture) {
			testutil.WriteFiles(t, f.repo, map[string]string{"wip.txt": "x"})
		}, req: test},
		"a new commit": {prep: func(t *testing.T, f *servedFixture) { f.commit(t) }, req: test},
		"a served failure that dirtied the tree": {prep: func(t *testing.T, f *servedFixture) {
			counted := f.r.verifySettings.Shards
			f.r.verifySettings.Shards = []verify.Shard{{Name: "cli", Run: []string{"echo x > made.txt; exit 1"}}}
			if resp, err := f.ask(verify.Request{Kind: verify.KindTest, Shard: []string{"cli"}}); err != nil || resp.Passed {
				t.Fatalf("response = %+v, err = %v, want a failure", resp, err)
			}
			if err := os.Remove(filepath.Join(f.repo, "made.txt")); err != nil {
				t.Fatal(err)
			}
			f.r.verifySettings.Shards = counted
		}, req: test},
		"a failure in the agent's process": {prep: func(t *testing.T, f *servedFixture) {
			settings := *f.r.verifySettings
			settings.Shards, settings.Test = nil, "exit 1"
			if rec, err := verify.Run(context.Background(), verify.Options{StateDir: f.r.d.StateDir, Kind: verify.KindTest, Settings: &settings}); err != nil || rec.Passed {
				t.Fatalf("record = %+v, err = %v, want a failure", rec, err)
			}
		}, req: test},
		"an excused failure in the agent's process": {prep: func(t *testing.T, f *servedFixture) {
			settings := *f.r.verifySettings
			settings.Shards, settings.Reports, settings.Known = nil, []string{"build/*.xml"}, []string{"k.t"}
			settings.Test = `mkdir -p build; echo '<testsuite><testcase classname="k" name="t"><failure/></testcase></testsuite>' > build/TEST.xml; exit 1`
			testutil.WriteFiles(t, f.repo, map[string]string{".git/info/exclude": "build/\n"})
			if rec, err := verify.Run(context.Background(), verify.Options{StateDir: f.r.d.StateDir, Kind: verify.KindTest, Settings: &settings}); err != nil || rec.Passed || !rec.Excused {
				t.Fatalf("record = %+v, err = %v, want an excused failure", rec, err)
			}
		}, req: test},
		"a named shard": {prep: func(*testing.T, *servedFixture) {}, req: verify.Request{Kind: verify.KindTest, Shard: []string{"cli"}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, runs := newCountedServed(t)
			f.inheritPass(t)
			tc.prep(t, f)
			if resp := f.mustPass(t, tc.req); runs() != 1 || strings.Contains(resp.Summary, "already passed") {
				t.Fatalf("%d runs, response = %+v; want the command run", runs(), resp)
			}
		})
	}
	t.Run("a tree that cannot be read", func(t *testing.T) {
		f, _ := newCountedServed(t)
		f.inheritPass(t)
		testutil.WriteFiles(t, f.repo, map[string]string{".git/index": "x"})
		if resp, err := f.ask(test); err == nil {
			t.Fatalf("response = %+v, want an error", resp)
		}
	})
}

func TestServedRerunAndPickStillRun(t *testing.T) {
	f, runs := newCountedServed(t)
	f.mustPass(t, verify.Request{Kind: verify.KindTest})
	ran := runs()
	f.mustPass(t, verify.Request{Kind: verify.KindTest, Shard: []string{"cli"}})
	if runs() == ran {
		t.Error("--shard was answered from the commit's pass")
	}
	if resp, err := f.ask(verify.Request{Kind: verify.KindTest, Rerun: true}); err == nil && strings.Contains(resp.Summary, "already passed") {
		t.Errorf("--rerun-failed was answered from the commit's pass: %+v", resp)
	}
	f.mustPass(t, verify.Request{Kind: verify.KindBuild})
	if got := strings.Count(f.seen(), "freeze"); got != 4 {
		t.Errorf("the agent was frozen %d times, want one for each of the 4 requests", got)
	}
}

// TestServedFailureDropsTheInheritedPass: a failed test that dirtied the tree
// stands for no commit in the records, yet it contradicts the inherited pass
// when it started on that commit.
func TestServedFailureDropsTheInheritedPass(t *testing.T) {
	for name, tc := range map[string]struct {
		command string
		dirty   bool
		known   bool // the one test it names already fails in CI
		kept    bool
	}{
		"left the tree dirty":       {command: "echo x > made.txt; exit 1"},
		"left the tree clean":       {command: "exit 1"},
		"started on a dirty tree":   {command: "exit 1", dirty: true, kept: true},
		"passed":                    {command: "true", kept: true},
		"failed a known test alone": {known: true, kept: true, command: `mkdir -p build; echo '<testsuite><testcase classname="k" name="t"><failure/></testcase></testsuite>' > build/TEST.xml; exit 1`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServed(t, tc.command)
			f.r.rec = &runstore.Record{InheritedVerify: &runstore.InheritedVerify{RunID: inheritOld, N: 1}}
			f.r.inherited = []verify.Record{{N: 1, Kind: verify.KindTest, Passed: true, FromRun: inheritOld}}
			if tc.known {
				f.r.verifySettings.Reports, f.r.verifySettings.Known = []string{"build/*.xml"}, []string{"k.t"}
			}
			if tc.dirty {
				if err := os.WriteFile(filepath.Join(f.repo, "wip.txt"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil {
				t.Fatal(err)
			}
			if n := len(f.r.runnerVerifyRecords()); n != 1 {
				t.Fatalf("%d records, want the one test", n)
			}
			if kept := len(f.r.inherited) == 1 && f.r.rec.InheritedVerify != nil; kept != tc.kept {
				t.Fatalf("inherited kept = %v, want %v", kept, tc.kept)
			}
		})
	}
}

// TestServedErrorDropsTheInheritedPass: a verify that ends in an error leaves no
// record, so nothing else would say its command may have failed.
func TestServedErrorDropsTheInheritedPass(t *testing.T) {
	unreadable := func(t *testing.T, f *servedFixture) {
		if err := os.WriteFile(filepath.Join(f.repo, ".git", "index"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		prep func(t *testing.T, f *servedFixture)
		req  verify.Request
		kept bool
	}{
		"the checkout cannot be read":          {prep: unreadable},
		"the checkout cannot be read, a rerun": {prep: unreadable, req: verify.Request{Rerun: true}},
		"the record cannot be written": {prep: func(t *testing.T, f *servedFixture) {
			dir := filepath.Join(f.r.d.StateDir, "verify")
			f.r.verifySettings.Test = "rm -rf " + dir + "; touch " + dir + "; exit 1"
		}},
		"a rerun with nothing to rerun": {prep: func(*testing.T, *servedFixture) {}, req: verify.Request{Rerun: true}, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServed(t, "true")
			f.r.rec = &runstore.Record{InheritedVerify: &runstore.InheritedVerify{RunID: inheritOld, N: 1}}
			f.r.inherited = []verify.Record{{N: 1, Kind: verify.KindTest, Passed: true, FromRun: inheritOld}}
			tc.prep(t, f)
			tc.req.Kind = verify.KindTest
			if resp, err := f.ask(tc.req); err == nil {
				t.Fatalf("response = %+v, want an error", resp)
			}
			if n := len(f.r.runnerVerifyRecords()); n != 0 {
				t.Fatalf("%d records, want none", n)
			}
			if kept := len(f.r.inherited) == 1 && f.r.rec.InheritedVerify != nil; kept != tc.kept {
				t.Fatalf("inherited kept = %v, want %v", kept, tc.kept)
			}
		})
	}
}
