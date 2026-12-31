package runner_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// ckptRig is a harness whose checkpointer the test drives: tick sends one
// poll and returns when it is done, and the run's clock moves only when
// the test moves it. Nothing in it waits for wall-clock time.
type ckptRig struct {
	*harness
	clock *testClock
	tick  func()
	logs  *bytes.Buffer // read only after the run
}

func newCkptRig(t *testing.T, cfg string) *ckptRig {
	t.Helper()
	tick := runner.DriveCheckpoints(t)
	// The fixture's 5-minute budget is too short for a clock moved by
	// minutes; the stages' own timeouts still count real time.
	h := prHarness(t, strings.Replace(cfg, "total: 5m", "total: 1h", 1))
	c := newClock()
	h.deps.Now = c.Now
	logs := &bytes.Buffer{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	return &ckptRig{harness: h, clock: c, tick: tick, logs: logs}
}

// settle polls, lets a quiet period and a rate window pass, and polls
// again: a new tip is pushed by the second poll unless something holds
// it back.
func (g *ckptRig) settle() {
	g.tick()
	g.clock.advance(runner.CheckpointMinGap)
	g.tick()
}

// remoteTip is the run branch's tip on the remote, "" when it is absent.
func remoteTip(t *testing.T, h *harness) string {
	t.Helper()
	return strings.TrimSpace(testutil.Git(t, h.remote, "for-each-ref", "--format=%(objectname)", "refs/heads/fugaro/"+runID))
}

// pushedHead is the pushed_head saved in the run record.
func pushedHead(t *testing.T, h *harness) string {
	t.Helper()
	rec, err := h.store.ReadRecord(context.Background())
	if err != nil {
		return ""
	}
	return rec.PushedHead
}

// countPushes makes the remote count the pushes it accepts (post-receive).
func countPushes(t *testing.T, h *harness) func() int {
	t.Helper()
	log := filepath.Join(t.TempDir(), "pushes")
	script := "#!/bin/sh\ncat >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(h.remote, "hooks", "post-receive"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() int {
		data, _ := os.ReadFile(log)
		return strings.Count(string(data), "\n")
	}
}

// commitWIP commits a file without verifying it and returns HEAD.
func commitWIP(t *testing.T, req agent.Request, name string) string {
	t.Helper()
	shell(t, req, "echo "+name+" > "+name+".txt && git add -A && git commit -qm 'wip "+name+"'")
	return strings.TrimSpace(testutil.Git(t, req.Dir, "rev-parse", "HEAD"))
}

// TestCheckpointPushesCommittedWorkMidStage is the incident: work
// committed in a long stage is on the remote before the stage ends.
func TestCheckpointPushesCommittedWorkMidStage(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		head := commitWIP(t, req, "wip")
		g.settle()
		if pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head {
			t.Errorf("the committed work is not on the remote mid-stage")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady || remoteTip(t, g.harness) != rec.HeadSHA {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if !strings.Contains(g.logs.String(), "checkpoint pushed") {
		t.Fatalf("no checkpoint logged:\n%s", g.logs)
	}
}

// TestCheckpointOnARefWithWorkflowFilesPushesItsOwnWork: the checkpoint
// guard asks the same question finalize's does — what did this run change —
// so it is measured against the commit the run was cut from too. A run
// started from console, which already carries a workflow file main does
// not have (the reported bug), keeps its checkpoints and pushes them.
func TestCheckpointOnARefWithWorkflowFilesPushesItsOwnWork(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	commitOnBranch(t, g.remote, "console", map[string]string{
		".github/workflows/console-tests.yml": "on: push\n",
	})
	setRef(t, g.harness, *refSpec("console"))
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		head := commitWIP(t, req, "wip")
		g.settle()
		if pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head {
			t.Errorf("the checkpoint was refused although the run changed no workflow file")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if strings.Contains(g.logs.String(), "no more checkpoint pushes") {
		t.Fatalf("the checkpoints were stopped:\n%s", g.logs)
	}
}

// TestCheckpointOnARunThatMergedANewerBase: the base branch gaining a
// workflow file while the run works is not this run's change, so a
// checkpoint after the agent merged that base is pushed as any checkpoint
// is, rather than refused and stopped for the rest of the run.
func TestCheckpointOnARunThatMergedANewerBase(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	seed := filepath.Join(t.TempDir(), "seed")
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		// The base branch moves on while the run works, as a dependabot
		// bump merged on main does.
		testutil.Git(t, filepath.Dir(seed), "clone", "--quiet", g.remote, seed)
		testutil.WriteFiles(t, seed, map[string]string{".github/workflows/person.yml": "on: push\n"})
		testutil.Git(t, seed, "add", "-A")
		testutil.Git(t, seed, "commit", "--quiet", "-m", "a person's CI")
		testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
		shell(t, req, "git fetch -q origin main && git merge -q --no-edit origin/main")
		head := commitWIP(t, req, "wip")
		g.settle()
		if pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head {
			t.Errorf("the checkpoint was refused although the run changed no workflow file")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if strings.Contains(g.logs.String(), "no more checkpoint pushes") {
		t.Fatalf("the checkpoints were stopped:\n%s", g.logs)
	}
}

// TestCheckpointIgnoresALocalBaseRefTheAgentMoved: the agent's own git (a
// fetch of the base branch, or an adversarial update-ref) can move the
// local origin/<base> tracking ref forward during the stage. Checkpoints
// judge "ahead of base" and scan from the base commit bootstrap froze
// (baseSHA), never that ref: a check on the ref would read 0 commits ahead
// forever (silently losing checkpoints), and a scan from it would read an
// empty range and push a secret.
func TestCheckpointIgnoresALocalBaseRefTheAgentMoved(t *testing.T) {
	const mounted = "mounted-moved-ref-secret-value"
	for _, c := range []struct {
		name   string
		commit string // the agent's commit
		pushed bool
	}{
		{"clean", "echo wip > wip.txt", true},
		{"secret", "echo " + mounted + " > leak.txt", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
			g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
			long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, c.commit+" && git add -A && git commit -qm wip")
				head := strings.TrimSpace(testutil.Git(t, req.Dir, "rev-parse", "HEAD"))
				shell(t, req, "git update-ref refs/remotes/origin/main HEAD")
				g.settle()
				switch {
				case c.pushed && (pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head):
					t.Errorf("a moved local base ref silently blocked the checkpoint")
				case !c.pushed && remoteHasBranch(t, g.harness):
					t.Errorf("a moved local base ref hid a secret from the checkpoint's scan")
				}
				shell(t, req, "git update-ref refs/remotes/origin/main HEAD~1 && git rm -q --ignore-unmatch leak.txt && git commit -qm tidy --allow-empty")
				return implement("feature")(t, ctx, req)
			}
			rec, err := g.run(t, long, review("ship", 0))
			if err != nil || rec.Outcome != runstore.OutcomeReady {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			if stopped := strings.Contains(g.logs.String(), "no more checkpoint pushes"); stopped == c.pushed || strings.Contains(g.logs.String(), mounted) {
				t.Fatalf("logs:\n%s", g.logs)
			}
		})
	}
}

// bareCommit adds an empty commit on top of from to branch in the bare
// repository remote, as someone else's push would, and returns it.
func bareCommit(t *testing.T, remote, branch, from string) string {
	t.Helper()
	parent := testutil.Git(t, remote, "rev-parse", from+"^{commit}")
	sha := testutil.Git(t, remote, "commit-tree", parent+"^{tree}", "-p", parent, "-m", "another commit on "+branch)
	testutil.Git(t, remote, "update-ref", "refs/heads/"+branch, sha)
	return sha
}

// headOf is the checkout's HEAD.
func headOf(t *testing.T, req agent.Request) string {
	t.Helper()
	return strings.TrimSpace(testutil.Git(t, req.Dir, "rev-parse", "HEAD"))
}

// TestCheckpointNeverPushesATipBehindTheBase: the base branch has two
// commits and the agent resets the run branch one back. That tip is neither
// the start nor pushed_head, but it holds nothing of the agent's: pushing
// it would create the remote run branch at an old base commit.
func TestCheckpointNeverPushesATipBehindTheBase(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	bareCommit(t, g.remote, "main", "main")
	reset := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		start := headOf(t, req)
		shell(t, req, "git reset -q --hard HEAD~1")
		g.settle()
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Errorf("a checkpoint pushed a tip behind the base: remote at %s", remoteTip(t, g.harness))
		}
		shell(t, req, "git reset -q --hard "+start)
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, reset, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestCheckpointFromAnotherRefWaitsForTheAgentsWork: a run launched with
// --ref develop and base_branch main starts at develop's tip, ahead of
// main. That start commit holds nothing of the agent's and is never
// pushed; the agent's first commit is.
func TestCheckpointFromAnotherRefWaitsForTheAgentsWork(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	bareCommit(t, g.remote, "develop", "main")
	setRef(t, g.harness, task.Spec{Ref: "develop"})
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		g.settle()
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Errorf("a checkpoint pushed the start commit with no work of the agent's: remote at %s", remoteTip(t, g.harness))
		}
		head := commitWIP(t, req, "wip")
		g.settle()
		if pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head {
			t.Errorf("the agent's first commit was not checkpointed")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestCheckpointNeverPushesATipBehindTheStart: --ref develop, develop is
// main plus D1 and D2 (the start is D2); the agent resets one back to D1.
// D1 is not the start, not the base and not behind the base, so only the
// behind-the-start check keeps it off the remote, where it would create the
// run branch at a commit with nothing of the agent's on it.
func TestCheckpointNeverPushesATipBehindTheStart(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	bareCommit(t, g.remote, "develop", "main")
	bareCommit(t, g.remote, "develop", "develop")
	setRef(t, g.harness, task.Spec{Ref: "develop"})
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "git reset -q --hard HEAD~1")
		g.settle()
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Errorf("a checkpoint pushed a tip behind the start: remote at %s", remoteTip(t, g.harness))
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestCheckpointNeverPushesATipBehindTheBaseAlone: --ref develop is behind
// main, and main is develop plus B1 and B2; the agent resets to B1. B1 is
// not the start, not the base and not behind the start, so only the
// behind-the-base check keeps it off the remote.
func TestCheckpointNeverPushesATipBehindTheBaseAlone(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	testutil.Git(t, g.remote, "update-ref", "refs/heads/develop", "refs/heads/main")
	b1 := bareCommit(t, g.remote, "main", "main")
	bareCommit(t, g.remote, "main", "main")
	setRef(t, g.harness, task.Spec{Ref: "develop"})
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "git reset -q --hard "+b1)
		g.settle()
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Errorf("a checkpoint pushed a tip behind the base: remote at %s", remoteTip(t, g.harness))
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestCheckpointNeverPushesTheBaseCommit: a run launched from a ref behind
// its base branch, whose agent moves the run branch to the base commit:
// that tip is not the start, nor pushed, nor behind the start, but it is
// the base itself and is never pushed.
func TestCheckpointNeverPushesTheBaseCommit(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	testutil.Git(t, g.remote, "update-ref", "refs/heads/develop", "refs/heads/main")
	base := bareCommit(t, g.remote, "main", "main")
	setRef(t, g.harness, task.Spec{Ref: "develop"})
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "git reset -q --hard "+base)
		g.settle()
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Errorf("a checkpoint pushed the base commit: remote at %s", remoteTip(t, g.harness))
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestCheckpointScansFromTheFetchedBase: the base branch moves on origin
// right after bootstrap fetched it. Checkpoints scan from a commit read
// and frozen at bootstrap — the run's start commit, the base of everything
// the push adds — which the checkout has, so they still push; a base read
// with a second ls-remote would name a commit the checkout lacks, and
// every scan would fail for the whole run.
func TestCheckpointScansFromTheFetchedBase(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	runner.SetFetchedBaseSeam(t, func() { bareCommit(t, g.remote, "main", "main") })
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		head := commitWIP(t, req, "wip")
		g.settle()
		if pushedHead(t, g.harness) != head || remoteTip(t, g.harness) != head {
			t.Errorf("the base moving after the fetch stopped the checkpoint")
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, long, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.logs.String(), "failed") {
		t.Fatalf("a checkpoint failed:\n%s", g.logs)
	}
}

// TestCheckpointScansEveryNewCommit: the scan covers every commit the push
// would add, not only the tip: a secret in a commit under an unrelated one
// stops checkpoints.
func TestCheckpointScansEveryNewCommit(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	const mounted = "mounted-buried-secret-value"
	g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
	leak := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo "+mounted+" > leak.txt && git add -A && git commit -qm leak")
		commitWIP(t, req, "unrelated")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a checkpoint pushed a secret buried under a later commit")
		}
		shell(t, req, "git rm -q leak.txt && git commit -qm unleak")
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, leak, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.logs.String(), "no more checkpoint pushes") || strings.Contains(g.logs.String(), mounted) {
		t.Fatalf("logs:\n%s", g.logs)
	}
}

// TestStageEndWaitsForARunningCheckpoint: a stage's end stops its
// checkpointer and waits for it: a checkpoint caught between its push and
// saving pushed_head finishes before the next stage starts, so no push or
// save ever runs alongside the stage loop.
func TestStageEndWaitsForARunningCheckpoint(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releasing sync.Once
	var finished atomic.Bool
	runner.SetCheckpointPushedSeam(t, func() {
		once.Do(func() {
			close(entered)
			<-release
			finished.Store(true)
		})
	})
	unblock := func() { releasing.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		g.tick()
		g.clock.advance(runner.CheckpointQuiet)
		go g.tick()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("the checkpoint never pushed")
		}
		// The stage ends while the checkpoint is held. A correct stop waits
		// for it; the hold ends on its own a little later.
		time.AfterFunc(300*time.Millisecond, unblock)
		return implement("feature")(t, ctx, req)
	}
	next := func(t *testing.T) {
		if !finished.Load() {
			t.Error("the next stage started while the last stage's checkpoint was still running")
			unblock()
		}
	}
	if _, err := g.run(t, long, probe(next, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
}

// TestStageEndDuringALandingCheckpointOpensTheDraft: the stage ends once the
// host has the commit but before git returns; the boundary still opens the
// draft.
func TestStageEndDuringALandingCheckpointOpensTheDraft(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	mark := filepath.Join(t.TempDir(), "landed")
	hook := "#!/bin/sh\n[ -e " + mark + " ] && exit 0\ntouch " + mark + "\nexec sleep 3 >/dev/null 2>&1\n"
	if err := os.WriteFile(filepath.Join(g.remote, "hooks", "post-receive"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		g.tick()
		g.clock.advance(runner.CheckpointQuiet)
		go g.tick()
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(mark); err == nil {
				return agent.Result{}, nil
			}
			if time.Now().After(deadline) {
				t.Fatal("the checkpoint never landed")
			}
		}
	}
	opened := func(t *testing.T) {
		if n := len(g.provider.State.PRs); n != 1 {
			t.Errorf("%d pull requests open after the stage, want the early draft", n)
		}
	}
	if _, err := g.run(t, long, probe(opened, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
}

// TestCheckpointWarningsAreRedacted: a failed push's error, and a refusal's
// reason, can carry text the host or the agent chose; neither reaches the
// log with a value the run redacts.
func TestCheckpointWarningsAreRedacted(t *testing.T) {
	const mounted = "mounted-warning-secret-value"
	for _, c := range []struct{ name, say, want string }{
		{"push failed", "token " + mounted + " is not valid here", "a checkpoint push failed"},
		{"refused", "refusing to allow a GitHub App to create or update workflow `.github/workflows/" + mounted + ".yml` without `workflows` permission", "no more checkpoint pushes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
			g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
			flag := filepath.Join(t.TempDir(), "refuse")
			if err := os.WriteFile(flag, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			hook := "#!/bin/sh\ncat >/dev/null\nif [ -e " + flag + " ]; then echo '" + c.say + "' >&2; exit 1; fi\n"
			if err := os.WriteFile(filepath.Join(g.remote, "hooks", "pre-receive"), []byte(hook), 0o755); err != nil {
				t.Fatal(err)
			}
			long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				commitWIP(t, req, "wip")
				g.settle()
				if remoteHasBranch(t, g.harness) {
					t.Error("the refused push reached the remote")
				}
				if err := os.Remove(flag); err != nil {
					t.Fatal(err)
				}
				return implement("feature")(t, ctx, req)
			}
			if _, err := g.run(t, long, review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(g.logs.String(), c.want) || strings.Contains(g.logs.String(), mounted) {
				t.Fatalf("logs:\n%s", g.logs)
			}
		})
	}
}

// TestCheckpointPanicIsRedacted: a panic is recovered and logged, and its
// message never carries a value the run redacts.
func TestCheckpointPanicIsRedacted(t *testing.T) {
	const mounted = "mounted-panic-secret-value"
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
	runner.SetCheckpointPushedSeam(t, func() { panic("boom " + mounted) })
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		g.settle()
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, long, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.logs.String(), "a checkpoint panicked") || strings.Contains(g.logs.String(), mounted) {
		t.Fatalf("logs:\n%s", g.logs)
	}
}

// TestBurstOfCommitsIsOnePush: commits closer together than the quiet
// period are one push, of the latest.
func TestBurstOfCommitsIsOnePush(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	pushes := countPushes(t, g.harness)
	burst := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		var last string
		for _, name := range []string{"one", "two", "three"} {
			last = commitWIP(t, req, name)
			g.tick()
			g.clock.advance(2 * time.Second)
		}
		if n := pushes(); n != 0 {
			t.Errorf("%d pushes inside the burst", n)
		}
		g.clock.advance(runner.CheckpointQuiet)
		g.tick()
		if n := pushes(); n != 1 || pushedHead(t, g.harness) != last {
			t.Errorf("after the burst: %d pushes, pushed %s, want 1 of %s", n, pushedHead(t, g.harness), last)
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, burst, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
}

// TestAtMostOnePushPerMinute: commits every 20 s are pushed at most once a
// minute, the tip at the end of the window.
func TestAtMostOnePushPerMinute(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	pushes := countPushes(t, g.harness)
	steady := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "c1")
		g.tick()
		g.clock.advance(runner.CheckpointQuiet)
		g.tick() // the first push, at T
		var last string
		for _, name := range []string{"c2", "c3"} {
			g.clock.advance(20 * time.Second)
			last = commitWIP(t, req, name)
			g.tick()
		}
		g.clock.advance(19 * time.Second) // T+59s
		g.tick()
		if n := pushes(); n != 1 {
			t.Errorf("%d pushes inside the minute, want 1", n)
		}
		g.clock.advance(time.Second) // T+60s: the window ended
		g.tick()
		if n := pushes(); n != 2 || pushedHead(t, g.harness) != last {
			t.Errorf("at the window's end: %d pushes, pushed %s, want 2 with %s", n, pushedHead(t, g.harness), last)
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, steady, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
}

// TestFailedPushRetriedByTheFallback: a refused push warns once and is
// retried checkpointFallback later, not at every poll.
func TestFailedPushRetriedByTheFallback(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	flag, tried := filepath.Join(t.TempDir(), "refuse"), filepath.Join(t.TempDir(), "tried")
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	hook := "#!/bin/sh\ncat >/dev/null\nif [ -e " + flag + " ]; then touch " + tried + "; echo 'try later' >&2; exit 1; fi\n"
	if err := os.WriteFile(filepath.Join(g.remote, "hooks", "pre-receive"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		head := commitWIP(t, req, "wip")
		g.tick()
		g.clock.advance(runner.CheckpointQuiet)
		g.tick()
		if _, err := os.Stat(tried); err != nil || remoteHasBranch(t, g.harness) {
			t.Fatalf("the first push was not tried, or not refused (%v)", err)
		}
		if err := os.Remove(flag); err != nil {
			t.Fatal(err)
		}
		g.clock.advance(time.Minute)
		g.tick()
		if remoteHasBranch(t, g.harness) {
			t.Error("a failed push was retried before the fallback")
		}
		g.clock.advance(runner.CheckpointFallback)
		g.tick()
		if pushedHead(t, g.harness) != head {
			t.Error("the fallback did not retry the push")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if n := strings.Count(g.logs.String(), "a checkpoint push failed"); n != 1 {
		t.Fatalf("%d push warnings, want 1:\n%s", n, g.logs)
	}
}

// noCost is a step whose agent reports no model cost of its own: the figure a
// scripted step carries is a stand-in for what a call spent, and a step that
// makes no call spends nothing (AB1b, D3009, C1.16).
func noCost(s step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := s(t, ctx, req)
		res.CostUSD = 0
		return res, err
	}
}

// TestIdlePollsNeverTouchTheRemote: once the tip is pushed, polls read
// only the checkout: with the remote gone, nothing fails and the provider
// is not called.
func TestIdlePollsNeverTouchTheRemote(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	pushes := countPushes(t, g.harness)
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		g.settle()
		calls := len(g.provider.Snapshot().Calls)
		away := g.remote + ".away"
		if err := os.Rename(g.remote, away); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			g.clock.advance(30 * time.Second)
			g.tick()
		}
		if err := os.Rename(away, g.remote); err != nil {
			t.Fatal(err)
		}
		if n := len(g.provider.Snapshot().Calls); n != calls || pushes() != 1 {
			t.Errorf("idle polls: provider calls %d -> %d, pushes %d", calls, n, pushes())
		}
		res, err := implement("feature")(t, ctx, req)
		res.CostUSD = 0 // noCost, as the review step below is wrapped
		return res, err
	}
	if _, err := g.run(t, long, noCost(review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(g.logs.String(), "\n") {
		if strings.Contains(l, "level=WARN") && !strings.Contains(l, "a retired key is written") {
			t.Fatalf("an idle poll warned:\n%s", g.logs)
		}
	}
}

// TestStageEndStopsTheCheckpointer: each stage has exactly one
// checkpointer, and none outlives the run.
func TestStageEndStopsTheCheckpointer(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	one := func(t *testing.T) {
		if n := runner.CheckpointersRunning(); n != 1 {
			t.Errorf("%d checkpointers running in a stage, want 1", n)
		}
	}
	if _, err := g.run(t, probe(one, implement("feature")), probe(one, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	if n := runner.CheckpointersRunning(); n != 0 {
		t.Fatalf("%d checkpointers outlived the run", n)
	}
}

// TestCheckpointNeverRewritesThePushedBranch: after the agent amends a
// pushed commit, checkpoints refuse (one warning) and finalize pushes the
// final branch as it always did.
func TestCheckpointNeverRewritesThePushedBranch(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false"))
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		first := commitWIP(t, req, "wip")
		g.settle()
		shell(t, req, "git commit -q --amend -m 'wip, amended'")
		g.settle()
		g.settle()
		if got := remoteTip(t, g.harness); got != first {
			t.Errorf("a checkpoint replaced the pushed commit: remote at %s, want %s", got, first)
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady || remoteTip(t, g.harness) != rec.HeadSHA {
		t.Fatalf("finalize did not push the final branch: rec = %+v, err = %v", rec, err)
	}
	if n := strings.Count(g.logs.String(), "were rewritten"); n != 1 {
		t.Fatalf("%d rewrite warnings, want 1:\n%s", n, g.logs)
	}
}

// TestCheckpointSkipsWorkflowCommits: on GitHub a commit that changes a
// workflow file is never pushed by a checkpoint; finalize refuses as today.
func TestCheckpointSkipsWorkflowCommits(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	ci := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "mkdir -p .github/workflows && echo 'on: push' > .github/workflows/ci.yml && git add -A && git commit -qm 'Add CI'")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a checkpoint pushed a workflow change")
		}
		return implementVerified(t, ctx, req)
	}
	runRefused(t, g.harness, ci, review("ship", 0))
	if n := strings.Count(g.logs.String(), "no more checkpoint pushes"); n != 1 {
		t.Fatalf("%d stop notices, want 1:\n%s", n, g.logs)
	}
}

// TestCheckpointStopsOnAKnownSecret: a commit holding a value the run
// redacts is never pushed mid-run, nor anything after it, even once a
// later commit removes the value.
func TestCheckpointStopsOnAKnownSecret(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ""))
	const mounted = "mounted-checkpoint-secret-value"
	g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
	leak := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo "+mounted+" > leak.txt && git add -A && git commit -qm leak")
		g.settle()
		shell(t, req, "git rm -q leak.txt && git commit -qm unleak")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a checkpoint pushed commits holding a secret value")
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, leak, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.logs.String(), "no more checkpoint pushes") || strings.Contains(g.logs.String(), mounted) {
		t.Fatalf("logs:\n%s", g.logs)
	}
}

// TestCheckpointsOffPushesNothingMidStage: git.pr.checkpoints false runs
// no checkpointer at all.
func TestCheckpointsOffPushesNothingMidStage(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", checkpoints: false"))
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if n := runner.CheckpointersRunning(); n != 0 {
			t.Errorf("%d checkpointers with checkpoints false", n)
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := g.run(t, long, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestNoCheckpointAfterHalt: once a halt is recorded, nothing is pushed
// mid-stage; finalize pushes as it does for any halt.
func TestNoCheckpointAfterHalt(t *testing.T) {
	b := newHandleBox(t)
	g := newCkptRig(t, prCfg(t, 2, ""))
	halted := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if !b.h.HaltNow(runCapHalt) {
			t.Fatal("HaltNow was refused")
		}
		commitWIP(t, req, "wip")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a checkpoint pushed after the halt")
		}
		return agent.Result{CostUSD: 1}, nil
	}
	rec, err := g.run(t, halted)
	if err != nil || rec.Status != runstore.StatusHalted {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestNoCheckpointAfterCancel: once a cancel is recorded, nothing is
// pushed mid-stage; finalize leaves the cancelled draft as today.
func TestNoCheckpointAfterCancel(t *testing.T) {
	b := newHandleBox(t)
	g := newCkptRig(t, prCfg(t, 2, ""))
	cancelled := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if !b.h.MarkCancelled() {
			t.Fatal("MarkCancelled was refused")
		}
		commitWIP(t, req, "wip")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a checkpoint pushed after the cancel")
		}
		if err := g.store.RequestCancel(context.Background()); err != nil {
			t.Fatal(err)
		}
		return blockUntilDone(t, ctx, req)
	}
	rec, err := g.run(t, cancelled)
	if err != nil || rec.Status != runstore.StatusCancelled {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestFollowUpDoesNotCheckpoint: a follow-up runs no checkpointer and
// pushes only at finalize, as in 0.5.0 (decision C6).
func TestFollowUpDoesNotCheckpoint(t *testing.T) {
	runner.DriveCheckpoints(t) // the first run's polls are never sent
	h := followUpHarness(t, "", nil, implement("feature"), review("ship", 0))
	start := remoteTip(t, h.harness)
	h.followUp(t, followID, runID, "")
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if n := runner.CheckpointersRunning(); n != 0 {
			t.Errorf("%d checkpointers in a follow-up", n)
		}
		commitWIP(t, req, "more")
		if got := remoteTip(t, h.harness); got != start {
			t.Errorf("the follow-up's branch moved mid-stage: %s -> %s", start, got)
		}
		return implement("again")(t, ctx, req)
	}
	rec, err := h.run(t, long, review("ship", 0))
	mustReady(t, rec, err)
}

// mount registers value as one of the job's secrets, under env.
func (h *harness) mount(env, value string) {
	h.deps.Env = append(h.deps.Env, env+"="+value, runner.SecretEnvsVar+"="+env)
}

// TestCheckpointIgnoresAPublicValue (#7548): a value Fugaro writes on every
// commit, or that the repository already holds, cannot be leaked by a push.
func TestCheckpointIgnoresAPublicValue(t *testing.T) {
	for _, c := range []struct{ name, value, author string }{
		{name: "the run's own identity", value: "fugaro"},
		{name: "the launcher's name", value: "person-1", author: "  author: launcher\n"},
		{name: "a word in a base file", value: "repository"},
		{name: "a word in a base path", value: "gitignore"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := strings.Replace(prCfg(t, 2, ""), "  base_branch: main\n", "  base_branch: main\n"+c.author, 1)
			g := newCkptRig(t, cfg)
			if c.author != "" {
				spec, err := g.store.ReadTask(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				spec.Author = authorSpec().Author
				g.setSpec(t, spec)
			}
			g.mount("REGISTRY_USERNAME", c.value)
			long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, "echo 'login: "+c.value+"' > login.txt && git add -A && git commit -qm login")
				g.settle()
				if remoteTip(t, g.harness) != headOf(t, req) {
					t.Error("the commit is not on the remote mid-stage")
				}
				return implement("feature")(t, ctx, req)
			}
			if _, err := g.run(t, long, review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(g.logs.String(), "no more checkpoint pushes") {
				t.Fatalf("the checkpoints were stopped:\n%s", g.logs)
			}
		})
	}
}

// TestCheckpointStopsOnANewSecret: what is public excuses only itself. A
// secret the repository does not hold still stops the checkpoints, and the
// warning names its variable.
func TestCheckpointStopsOnANewSecret(t *testing.T) {
	const password = "hunter2-new-password"
	for name, env := range map[string][]string{
		"beside a public one":             {"REGISTRY_USERNAME=fugaro", "REGISTRY_PASSWORD=" + password, runner.SecretEnvsVar + "=REGISTRY_USERNAME,REGISTRY_PASSWORD"},
		"in one value with a public line": {"REGISTRY_PASSWORD=fugaro\n" + password, runner.SecretEnvsVar + "=REGISTRY_PASSWORD"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newCkptRig(t, prCfg(t, 2, ""))
			g.deps.Env = append(g.deps.Env, env...)
			leak := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				clean := commitWIP(t, req, "wip")
				g.settle()
				shell(t, req, "echo "+password+" > leak.txt && git add -A && git commit -qm leak")
				g.settle()
				if tip := remoteTip(t, g.harness); tip != clean {
					t.Errorf("the remote is at %q, want the clean commit %s", tip, clean)
				}
				return implement("feature")(t, ctx, req)
			}
			if _, err := g.run(t, leak, review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			if logs := g.logs.String(); !strings.Contains(logs, "the new commits hold the value of REGISTRY_PASSWORD") || strings.Contains(logs, password) {
				t.Fatalf("logs:\n%s", logs)
			}
		})
	}
}

// TestCheckpointStopsWhenTheLookupFails: what cannot be read is not public.
func TestCheckpointStopsWhenTheLookupFails(t *testing.T) {
	runner.FailPublicLookup(t)
	g := newCkptRig(t, prCfg(t, 2, ""))
	g.mount("REGISTRY_USERNAME", "repository")
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo repository > word.txt && git add -A && git commit -qm word")
		g.settle()
		if remoteHasBranch(t, g.harness) {
			t.Error("a commit was pushed though the lookup failed")
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, long, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.logs.String(), "no more checkpoint pushes") {
		t.Fatalf("logs:\n%s", g.logs)
	}
}

// TestStageEndDuringTheLookupStillPushes: a lookup the stage's end cut off
// says nothing about the commits, so the boundary checks and pushes them.
func TestStageEndDuringTheLookupStillPushes(t *testing.T) {
	entered := make(chan struct{})
	runner.HoldPublicLookup(t, func() { close(entered) })
	g := newCkptRig(t, prCfg(t, 2, ""))
	g.mount("REGISTRY_USERNAME", "repository")
	var head string
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo repository > word.txt && git add -A && git commit -qm word")
		head = headOf(t, req)
		g.tick()
		g.clock.advance(runner.CheckpointQuiet)
		go g.tick()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("the checkpoint never looked the value up")
		}
		return agent.Result{}, nil
	}
	pushed := func(t *testing.T) {
		if tip := remoteTip(t, g.harness); tip != head {
			t.Errorf("after the stage the remote is at %q, want %s", tip, head)
		}
	}
	if _, err := g.run(t, long, probe(pushed, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.logs.String(), "no more checkpoint pushes") {
		t.Fatalf("the checkpoints were stopped:\n%s", g.logs)
	}
}
