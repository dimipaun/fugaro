package runner_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// preflightIn is cfg at version 2 with commands as its workflow's preflight.
func preflightIn(t *testing.T, cfg string, commands ...string) string {
	t.Helper()
	list := "    commands:\n      preflight:\n"
	for _, c := range commands {
		list += "        - " + strconv.Quote(c) + "\n"
	}
	out := strings.NewReplacer("version: 1\n", "version: 2\n", "    commands:\n", list,
		"build: sh build.sh\n", "build: [sh build.sh]\n", "test: sh test.sh\n", "test: [sh test.sh]\n").Replace(cfg)
	if !strings.Contains(out, "version: 2\n") || !strings.Contains(out, list) {
		t.Fatal("the fixture has no version or no commands line")
	}
	return out
}

func preflightYAML(t *testing.T, commands ...string) string {
	t.Helper()
	return preflightIn(t, testutil.FixtureFiles(t)["fugaro.yaml"], commands...)
}

// preflightLayer is runnerLayer with its own preflight list.
func preflightLayer(commands ...string) string {
	out := runnerLayer + "preflight:\n"
	for _, c := range commands {
		out += "  - " + strconv.Quote(c) + "\n"
	}
	return out
}

func preflightHarness(t *testing.T, cfg string, spec *task.Spec) (*harness, *bytes.Buffer) {
	t.Helper()
	h := newHarnessFiles(t, cfg, spec, nil)
	logs := &bytes.Buffer{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	return h, logs
}

// stopsBeforeStages runs h and fails when anything past the preflight happened.
func stopsBeforeStages(t *testing.T, h *harness) *runstore.Record {
	t.Helper()
	calls := len(h.agent.calls)
	prs := len(h.provider.State.PRs)
	refs := testutil.Git(t, h.remote, "for-each-ref")
	rec, _ := h.run(t)
	if rec == nil {
		t.Fatal("the run left no record")
	}
	if n := len(h.agent.calls) - calls; n != 0 {
		t.Errorf("%d agent stages ran", n)
	}
	if got := testutil.Git(t, h.remote, "for-each-ref"); got != refs {
		t.Errorf("the remote changed:\n%s\nwas:\n%s", got, refs)
	}
	if n := len(h.provider.State.PRs) - prs; n != 0 {
		t.Errorf("%d pull requests opened", n)
	}
	if rec.Outcome != runstore.OutcomeNone {
		t.Errorf("outcome = %s, want none", rec.Outcome)
	}
	return rec
}

func preflightFails(t *testing.T, h *harness) string {
	t.Helper()
	rec := stopsBeforeStages(t, h)
	if rec.Status != runstore.StatusInfraError || rec.FailureClass != failure.PreflightFailed {
		t.Fatalf("status %s, class %s, reason %q", rec.Status, rec.FailureClass, rec.Reason)
	}
	return rec.Reason
}

func ranLines(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(b)), " ")
}

func TestPreflightPassesThenStarts(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ran")
	h, _ := preflightHarness(t, preflightYAML(t, "echo repo >> "+out), layerSpec(preflightLayer("echo project >> "+out)))
	var seen string
	first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		seen = ranLines(t, out)
		return implement("feature")(t, ctx, req)
	}
	rec, err := h.run(t, first, review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if seen != "project repo" || ranLines(t, out) != seen {
		t.Fatalf("before the first stage %q, in all %q, want project then repo, once", seen, ranLines(t, out))
	}
}

func TestPreflightStopsAtFirstFailure(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	h, logs := preflightHarness(t, preflightYAML(t, "true", "echo no daemon; exit 3", "touch "+ran), nil)
	got := preflightFails(t, h)
	if want := `repo preflight failed: "echo no daemon; exit 3" exited 3: no daemon`; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the third command ran: %v", err)
	}
	if !strings.Contains(logs.String(), `tail="no daemon"`) {
		t.Errorf("the log lacks the tail:\n%s", logs)
	}
}

func TestPreflightProjectFailureNamesProject(t *testing.T) {
	h, _ := preflightHarness(t, "", layerSpec(preflightLayer("exit 2")))
	if got := preflightFails(t, h); !strings.HasPrefix(got, "project preflight failed: ") {
		t.Errorf("reason = %q", got)
	}
}

func TestPreflightLayerNotApplied(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ran")
	cfg := strings.Replace(preflightYAML(t, "echo repo >> "+out), "project: aurora\n", "project: aurora\ngcp_project: other-gcp-project\n", 1)
	h, _ := preflightHarness(t, oauthCfg(t, cfg), layerSpec(preflightLayer("echo project >> "+out)))
	oauthEnv(h)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.ProjectLayer == nil || rec.ProjectLayer.Applied {
		t.Fatalf("rec = %+v, err = %v, want a layer that did not apply", rec, err)
	}
	if got := ranLines(t, out); got != "repo" {
		t.Fatalf("ran %q, want the repository's list alone", got)
	}
}

func TestPreflightTimeout(t *testing.T) {
	runner.SetPreflightTimeout(t, time.Second)
	h, _ := preflightHarness(t, preflightYAML(t, "sleep 30"), nil)
	start := time.Now()
	got := preflightFails(t, h)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("the run took %s", d)
	}
	if want := `repo preflight failed: "sleep 30" timed out after 1s`; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

// A timed-out command's own children go with it, and its changes are undone
// although the list's context is dead by then.
func TestPreflightTimeoutKillsChildrenAndUndoes(t *testing.T) {
	// Long enough for a loaded machine to write the pid first.
	runner.SetPreflightTimeout(t, 3*time.Second)
	pid := filepath.Join(t.TempDir(), "pid")
	h, _ := preflightHarness(t, preflightYAML(t, "echo x > junk.txt; sleep 30 & echo $! > "+pid+"; wait"), nil)
	preflightFails(t, h)
	if _, err := os.Stat(filepath.Join(h.deps.WorkDir, "junk.txt")); !os.IsNotExist(err) {
		t.Errorf("junk.txt is still there: %v", err)
	}
	child := ranLines(t, pid)
	if child == "" {
		t.Fatal("the command left no child pid")
	}
	for end := time.Now().Add(3 * time.Second); exec.Command("kill", "-0", child).Run() == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the child outlived its command")
		}
	}
}

func TestPreflightLimitIsShared(t *testing.T) {
	runner.SetPreflightTimeout(t, 5*time.Second)
	out := filepath.Join(t.TempDir(), "ran")
	// Two spellings: an exact repeat runs once.
	h, _ := preflightHarness(t, preflightYAML(t, "sleep 3; echo first >> "+out, "sleep 3; echo second >> "+out), nil)
	if got := preflightFails(t, h); !strings.Contains(got, "timed out after 5s") {
		t.Errorf("reason = %q", got)
	}
	if got := ranLines(t, out); got != "first" {
		t.Errorf("finished %q, want the first alone", got)
	}
}

func TestPreflightCutAtReserve(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "sleep 30"), nil)
	// The first reading is the run's start: of its 5m, 4m27s are gone and the
	// 30s reserve is 3s away.
	var started atomic.Bool
	h.deps.Now = func() time.Time {
		if !started.Swap(true) {
			return time.Now().Add(-4*time.Minute - 27*time.Second)
		}
		return time.Now()
	}
	if got, want := preflightFails(t, h), `repo preflight failed: "sleep 30" was cut at the finalize reserve`; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

func TestPreflightCancelled(t *testing.T) {
	for name, tc := range map[string]struct {
		poll    time.Duration
		command string
	}{
		"seen by the watcher": {20 * time.Millisecond, "echo x > junk.txt; touch %s; sleep 30"},
		// The command ends before the watcher's next poll.
		"marker only": {time.Hour, "echo x > junk.txt; touch %s; sleep 1; exit 3"},
	} {
		t.Run(name, func(t *testing.T) {
			started := filepath.Join(t.TempDir(), "started")
			h, _ := preflightHarness(t, preflightYAML(t, strings.Replace(tc.command, "%s", started, 1)), nil)
			h.deps.CancelPoll = tc.poll
			go onceStarted(started, func() { _ = h.store.RequestCancel(context.Background()) })
			start := time.Now()
			rec := stopsBeforeStages(t, h)
			if rec.Status != runstore.StatusCancelled || rec.FailureClass != failure.Cancelled || rec.Reason != "cancelled during preflight" {
				t.Fatalf("status %s, class %s, reason %q", rec.Status, rec.FailureClass, rec.Reason)
			}
			if d := time.Since(start); d > 15*time.Second {
				t.Errorf("the cancel took %s", d)
			}
			// The undo has a context of its own: the run's is cancelled by now.
			if _, err := os.Stat(filepath.Join(h.deps.WorkDir, "junk.txt")); !os.IsNotExist(err) {
				t.Errorf("junk.txt is still there: %v", err)
			}
		})
	}
}

// onceStarted calls f when path appears.
func onceStarted(path string, f func()) {
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			f()
			return
		}
	}
}

// An execution stopped with no cancel marker is not a broken environment, and
// its record does not wait behind an undo: the container is going away.
func TestPreflightInterrupted(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	h, _ := preflightHarness(t, preflightYAML(t, "echo x > junk.txt; touch "+started+"; sleep 30"), nil)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go onceStarted(started, stop)
	rec, err := runner.Run(ctx, h.deps)
	if err == nil || rec.FailureClass != failure.InfraError || !strings.HasPrefix(rec.Reason, "interrupted (execution stopped)") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(h.deps.WorkDir, "junk.txt")); err != nil {
		t.Errorf("the undo ran in a stopped execution: %v", err)
	}
}

func TestPreflightHalted(t *testing.T) {
	b := newHandleBox(t)
	started := filepath.Join(t.TempDir(), "started")
	h, _ := preflightHarness(t, preflightYAML(t, "touch "+started+"; sleep 1; exit 3"), nil)
	go onceStarted(started, func() { b.h.HaltNow(runCapHalt) })
	rec := stopsBeforeStages(t, h)
	if rec.Status != runstore.StatusHalted || rec.FailureClass != failure.HaltedBudget || rec.Halt == nil || rec.Halt.Reason != runstore.HaltRunCap {
		t.Fatalf("record = %+v", rec)
	}
}

func TestPreflightRunsInFollowUp(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ran")
	h := followUpHarness(t, preflightIn(t, followUpYAML(t, ""), "echo run >> "+out), nil)
	if got := ranLines(t, out); got != "run" {
		t.Fatalf("the first run ran it %q", got)
	}
	h.followUp(t, "20260926-231530-bcde", runID, "Go on")
	var seen string
	first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		seen = ranLines(t, out)
		return implement("again")(t, ctx, req)
	}
	if _, err := h.run(t, first, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if seen != "run run" {
		t.Fatalf("before the follow-up's first stage: %q", seen)
	}
}

func TestPreflightSkippedInReview(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "exit 1"), reviewTaskSpec("reviewonly", reviewOnlyYAML, 7))
	pushReviewBranch(t, h, "feature", func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"})
	})
	addPR(h, 7, "feature", "")
	if rec, err := h.run(t, review("ship", 0)); err != nil || len(h.agent.calls) == 0 {
		t.Fatalf("rec = %+v, err = %v, calls %d", rec, err, len(h.agent.calls))
	}
}

func TestPreflightLeavesCheckoutAsItWas(t *testing.T) {
	state := func(t *testing.T, dir string) string {
		return strings.Join([]string{testutil.Git(t, dir, "symbolic-ref", "HEAD"), testutil.Git(t, dir, "rev-parse", "HEAD"),
			testutil.Git(t, dir, "ls-files", "--stage"), testutil.Git(t, dir, "status", "--porcelain")}, "\n--\n")
	}
	const mess = `echo changed >> test.sh; echo a > a.txt; git add a.txt test.sh
git switch -q -c x; git -c user.name=t -c user.email=t@example.invalid commit -qm mess
echo again >> test.sh; git add test.sh; echo b > b.txt`
	for name, end := range map[string]string{"success": "", "failure": "\nexit 1"} {
		t.Run(name, func(t *testing.T) {
			before := filepath.Join(t.TempDir(), "before")
			record := "{ git symbolic-ref HEAD; echo --; git rev-parse HEAD; echo --; git ls-files --stage; echo --; git status --porcelain; } > " + before
			h, logs := preflightHarness(t, preflightYAML(t, record, mess+end), nil)
			var after string
			if end == "" {
				first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
					after = state(t, req.Dir)
					return implement("feature")(t, ctx, req)
				}
				if _, err := h.run(t, first, review("ship", 0)); err != nil {
					t.Fatal(err)
				}
			} else {
				preflightFails(t, h)
				after = state(t, h.deps.WorkDir)
			}
			b, err := os.ReadFile(before)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := strings.TrimSpace(after), strings.TrimSpace(string(b)); got != want {
				t.Errorf("the checkout is\n%s\nwas\n%s", got, want)
			}
			if !strings.Contains(logs.String(), "preflight changed the checkout; the changes were undone") {
				t.Errorf("no undo line:\n%s", logs)
			}
		})
	}
}

// A new file the undo cannot remove ends the run: an agent would commit it.
func TestPreflightUndoFailureStops(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a read-only directory")
	}
	h, logs := preflightHarness(t, preflightYAML(t, "mkdir -p mod/x; echo a > mod/x/a; chmod 555 mod/x"), nil)
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(h.deps.WorkDir, "mod", "x"), 0o755) })
	rec := stopsBeforeStages(t, h)
	if rec.Status != runstore.StatusInfraError || rec.FailureClass != failure.InfraError || !strings.HasPrefix(rec.Reason, "undoing the preflight's changes: ") {
		t.Errorf("status %s, class %s, reason %q", rec.Status, rec.FailureClass, rec.Reason)
	}
	if !strings.Contains(logs.String(), "preflight may have left changes in the checkout") || strings.Contains(logs.String(), "the changes were undone") {
		t.Errorf("the log claims the undo:\n%s", logs)
	}
}

func TestPreflightRedactsSecrets(t *testing.T) {
	h, logs := preflightHarness(t, preflightYAML(t, `echo "the secret is $FIXTURE_FAILS_FILE"; exit 1`), nil)
	got := preflightFails(t, h)
	if !strings.HasSuffix(got, "the secret is [REDACTED]") || !strings.Contains(logs.String(), "the secret is") {
		t.Errorf("reason = %q, log:\n%s", got, logs)
	}
	if strings.Contains(got, h.failsFile) || strings.Contains(logs.String(), h.failsFile) {
		t.Errorf("the secret's value is in the reason %q or the log:\n%s", got, logs)
	}
}

func TestPreflightBadGitConfigStops(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "git config filter.f.clean true"), nil)
	t.Cleanup(gitops.Harden())
	rec := stopsBeforeStages(t, h)
	if rec.FailureClass != failure.ConfigInvalid || !strings.Contains(rec.Reason, "filter.f.clean") {
		t.Fatalf("class %s, reason %q", rec.FailureClass, rec.Reason)
	}
}

func TestPreflightBackgroundProcess(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "sleep 60 &"), nil)
	start := time.Now()
	var began time.Duration
	first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		began = time.Since(start)
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, first, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if began == 0 || began > 10*time.Second {
		t.Fatalf("the first stage began after %s", began)
	}
}

func TestPreflightStdinIsEmpty(t *testing.T) {
	runner.SetPreflightTimeout(t, 5*time.Second)
	h, _ := preflightHarness(t, preflightYAML(t, "cat"), nil)
	if rec, err := h.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

func TestPreflightSilentFailure(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "exit 4"), nil)
	if got := preflightFails(t, h); !strings.HasSuffix(got, "exited 4") {
		t.Errorf("reason = %q", got)
	}
}

func TestPreflightMessageIsOneLine(t *testing.T) {
	const long = "echo a comment long enough to pass the sixty characters kept\nprintf '%05000d' 0\nexit 127"
	h, _ := preflightHarness(t, "", layerSpec(preflightLayer(long)))
	got := preflightFails(t, h)
	if strings.Contains(got, "\n") || utf8.RuneCountInString(got) > 200 || !strings.Contains(got, "exited 127: 000") {
		t.Errorf("reason (%d characters) = %q", utf8.RuneCountInString(got), got)
	}
}

// commitInSub gives sub a commit of its own, so its entry in the checkout moves.
const commitInSub = `git init -q sub; git -C sub -c user.name=t -c user.email=t@example.invalid commit -q --allow-empty -m x`

// A submodule a command moved cannot be put back, and an agent would commit it.
func TestPreflightMovedSubmoduleStops(t *testing.T) {
	h, logs := preflightHarness(t, preflightYAML(t, commitInSub), nil)
	addGitlink(t, h, "sub")
	rec := stopsBeforeStages(t, h)
	if want := "undoing the preflight's changes: submodule sub is still changed"; rec.Status != runstore.StatusInfraError || rec.Reason != want {
		t.Errorf("status %s, reason %q, want %q", rec.Status, rec.Reason, want)
	}
	if !strings.Contains(logs.String(), "preflight may have left changes in the checkout") || strings.Contains(logs.String(), "the changes were undone") {
		t.Errorf("the log claims the undo:\n%s", logs)
	}
}

// A submodule that differed before the preflight stops the run only when a
// command moved it further. The cache warm moves it here, and only warns.
func TestPreflightSubmoduleAlreadyMoved(t *testing.T) {
	for name, tc := range map[string]struct {
		command string
		stops   bool
	}{
		"untouched":   {"true", false},
		"moved again": {commitInSub, true},
	} {
		t.Run(name, func(t *testing.T) {
			warm := fillWarm + "; " + commitInSub
			// Version 2 writes a warm as a list of lines.
			yaml := strings.Replace(warmYAML(t, warm), "warm: '"+warm+"'", "warm: ['"+warm+"']", 1)
			f := newWarmFixture(t, preflightIn(t, yaml, tc.command))
			addGitlink(t, f.h, "sub")
			if tc.stops {
				if rec := stopsBeforeStages(t, f.h); !strings.Contains(rec.Reason, "submodule sub is still changed") {
					t.Errorf("reason = %q", rec.Reason)
				}
			} else if _, err := f.h.run(t, implement("feature"), review("ship", 0)); err != nil {
				t.Fatal(err)
			} else if strings.Contains(f.logs.String(), "preflight changed the checkout") {
				t.Errorf("the log blames a preflight that changed nothing:\n%s", f.logs)
			}
			if !strings.Contains(f.logs.String(), "cache warm may have left changes in the checkout") {
				t.Errorf("the warm moved no submodule:\n%s", f.logs)
			}
		})
	}
}

// A file git shows as changed however often it is checked out (its line endings
// are not what .gitattributes asks for) never stops a run. The slow filter makes
// the clone's index a second younger than the file, so git trusts it and shows
// no difference until the undo rebuilds the index.
func TestPreflightLineEndingDifferencePasses(t *testing.T) {
	h, _ := preflightHarness(t, preflightYAML(t, "true"), nil)
	seed := filepath.Join(t.TempDir(), "seed")
	testutil.Git(t, filepath.Dir(seed), "clone", "--quiet", h.remote, seed)
	for _, f := range [][2]string{{"eol.txt", "a\r\n"}, {"z.slow", "z\n"}, {".gitattributes", "eol.txt text\nz.slow filter=slow\n"}} {
		testutil.WriteFiles(t, seed, map[string]string{f[0]: f[1]})
		testutil.Git(t, seed, "add", f[0])
		testutil.Git(t, seed, "commit", "--quiet", "-m", f[0])
	}
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	testutil.Git(t, seed, "config", "--global", "filter.slow.smudge", "sleep 2; cat")
	var differs string
	first := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		differs = testutil.Git(t, req.Dir, "diff", "--name-only", "HEAD")
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, first, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(differs, "eol.txt") {
		t.Fatalf("git shows %q as changed, want eol.txt: the test proves nothing", differs)
	}
}
