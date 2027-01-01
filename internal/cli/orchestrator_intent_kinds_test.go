package cli

//fugaro:labels orchestrator

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const kindPR = 7

// kindOf is one kind's spec as its intent states it, and the task stored for it.
func kindOf(kind orchestrator.IntentKind) (orchestrator.Spec, *task.Spec) {
	spec := residentFieldSpec()
	switch kind {
	case orchestrator.IntentRebase:
		spec.Recipe = orchestrator.RecipeRebase
	case orchestrator.IntentReview:
		spec.Recipe = orchestrator.RecipeReview
	case orchestrator.IntentJudge:
		spec.Recipe = orchestrator.RecipeMergeJudge
	}
	ts := residentTaskOf(spec, "dana@example.com")
	ts.RunID, ts.Repo, ts.Ref, ts.Engine = fuID, spec.Repo, "main", "fast"
	switch kind {
	case orchestrator.IntentFollowUp, orchestrator.IntentRebase:
		ts.Branch, ts.PR, ts.PreviousRun = "fugaro/"+rootID, kindPR, rootID
	case orchestrator.IntentReview:
		ts.Mode, ts.ReviewPRs = recipe.ModeReview, []int{kindPR}
	case orchestrator.IntentJudge:
		ts.Mode, ts.ReviewPRs = recipe.ModeEvaluate, []int{kindPR}
	}
	if kind != orchestrator.IntentRun {
		spec.PR = kindPR
	}
	spec.Kind, spec.Engine, spec.Base = kind, "fast", "main"
	return spec, ts
}

func kindFence(t *testing.T, kind orchestrator.IntentKind, change func(*orchestrator.Spec, *task.Spec)) error {
	t.Helper()
	spec, ts := kindOf(kind)
	// The digest is of the changed task: these are the fences behind it.
	change(&spec, ts)
	raw, err := ts.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	digest := task.Digest(raw)
	if spec.TaskDigest == "" {
		spec.TaskDigest = orchestrator.Digest(digest)
	}
	chain := &prChain{Branch: "fugaro/" + rootID, Ref: "main"}
	chain.Previous.RunID = rootID
	return residentRunIsTheItems(spec, "acme-app", ts, digest, chain)
}

func TestResidentAdmitsOnlyTheIntent(t *testing.T) {
	all := []orchestrator.IntentKind{orchestrator.IntentRun, orchestrator.IntentFollowUp, orchestrator.IntentRebase, orchestrator.IntentReview, orchestrator.IntentJudge}
	for _, kind := range all {
		if err := kindFence(t, kind, func(*orchestrator.Spec, *task.Spec) {}); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		for _, other := range append(all, orchestrator.IntentLand) {
			same := kind == other
			// A rebase and a follow-up are one shape of task: the recipe tells them apart.
			if kind != orchestrator.IntentRun && kind != orchestrator.IntentReview && kind != orchestrator.IntentJudge &&
				(other == orchestrator.IntentFollowUp || other == orchestrator.IntentRebase) {
				same = true
			}
			if err := kindFence(t, kind, func(s *orchestrator.Spec, _ *task.Spec) { s.Kind = other }); (err == nil) != same {
				t.Errorf("a %s task for a %s intent: %v", kind, other, err)
			}
		}
		for name, tc := range map[string]struct {
			want   string
			change func(*orchestrator.Spec, *task.Spec)
		}{
			"digest":       {"is not the one its intent names", func(s *orchestrator.Spec, _ *task.Spec) { s.TaskDigest = orchestrator.Digest(task.Digest([]byte("x"))) }},
			"pull request": {"", func(s *orchestrator.Spec, _ *task.Spec) { s.PR += 1 }},
			"recipe":       {"about the recipe", func(s *orchestrator.Spec, _ *task.Spec) { s.Recipe = "other" }},
			"engine":       {"about the engine", func(s *orchestrator.Spec, _ *task.Spec) { s.Engine = "" }},
			"base":         {"about the base branch", func(s *orchestrator.Spec, _ *task.Spec) { s.Base = "release" }},
			"title":        {"has no title", func(_ *orchestrator.Spec, ts *task.Spec) { ts.Title, ts.Task = "", "" }},
			"repository":   {"", func(s *orchestrator.Spec, _ *task.Spec) { s.Repo = "acme/other" }},
		} {
			if err := kindFence(t, kind, tc.change); err == nil || !strings.Contains(err.Error(), tc.want) || len(err.Error()) > 160 && tc.want != "" {
				t.Errorf("%s of a %s: %v", name, kind, err)
			}
		}
	}
	spec, ts := kindOf(orchestrator.IntentRun)
	if err := residentRunIsTheItems(spec, "acme-app", ts, "sha256:x", nil); err == nil || !strings.Contains(err.Error(), "names no stored task") {
		t.Errorf("an intent with a kind and no digest: %v", err)
	}
}

// storedDigest seeds the kind's task and names its digest in the spec.
func storedDigest(t *testing.T, f *launcherFixture, kind orchestrator.IntentKind) orchestrator.Spec {
	t.Helper()
	spec, ts := kindOf(kind)
	ts.Engine, spec.Engine = "", ""
	s := seedTaskRun(t, f.cloudFixture, fuID, ts)
	_, digest, err := f.runStore(t, s.RunID()).ReadTaskDigest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.TaskDigest = orchestrator.Digest(digest)
	return spec
}

func TestResidentAdmitsOnlyTheIntentAndStartsIt(t *testing.T) {
	for _, kind := range []orchestrator.IntentKind{orchestrator.IntentRun, orchestrator.IntentFollowUp, orchestrator.IntentReview} {
		t.Run(string(kind), func(t *testing.T) {
			f := newLauncherFixture(t)
			seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
			spec := storedDigest(t, f, kind)
			start := func(spec orchestrator.Spec) error {
				if kind == orchestrator.IntentFollowUp {
					return f.resident(t).LaunchFollowUp(context.Background(), orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
				}
				_, err := f.resident(t).Launch(context.Background(), spec, fuID)
				return err
			}
			other := spec
			other.TaskDigest = orchestrator.Digest(task.Digest([]byte("x")))
			if err := start(other); err == nil || len(f.run.Executions()) != 0 {
				t.Fatalf("another digest: %v, %d executions", err, len(f.run.Executions()))
			}
			if err := start(spec); err != nil || len(f.run.Executions()) != 1 {
				t.Fatalf("%v, %d executions", err, len(f.run.Executions()))
			}
			if readSpec(t, f.cloudFixture, fuID).TitleLine() == "" {
				t.Error("the run has no title")
			}
		})
	}
}

func rawTask(t *testing.T, f *launcherFixture, runID string) []byte {
	t.Helper()
	raw, err := f.runStore(t, runID).ReadFile(context.Background(), "task.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIntentKindDaemonStartsTheStoredTask(t *testing.T) {
	for _, kind := range []orchestrator.IntentKind{orchestrator.IntentRun, orchestrator.IntentFollowUp} {
		t.Run(string(kind), func(t *testing.T) {
			f := newLauncherFixture(t)
			ctx := context.Background()
			seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
			spec := residentFieldSpec()
			spec.Kind, spec.External = kind, ""
			if kind == orchestrator.IntentFollowUp {
				spec.PR = kindPR
			}
			prepare := func(l *orchestratorLauncher) (orchestrator.StoredTask, error) {
				if spec.PR != 0 {
					return (&orchestratorFollowUpLauncher{base: l}).PrepareFollowUp(ctx, orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
				}
				return l.PrepareTask(ctx, spec, fuID)
			}
			launch := func(l *orchestratorLauncher, spec orchestrator.Spec) error {
				if spec.PR != 0 {
					return (&orchestratorFollowUpLauncher{base: l}).LaunchFollowUp(ctx, orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
				}
				_, err := l.Launch(ctx, spec, fuID)
				return err
			}
			stored, err := prepare(f.launcher(t))
			if err != nil {
				t.Fatal(err)
			}
			before := rawTask(t, f, fuID)
			if string(stored.Digest) != task.Digest(before) || stored.Base != "main" || len(f.run.Executions()) != 0 {
				t.Fatalf("stored %+v, %d executions", stored, len(f.run.Executions()))
			}
			if readSpec(t, f.cloudFixture, fuID).TitleLine() == "" {
				t.Error("the task has no title")
			}
			spec.Base, spec.TaskDigest = stored.Base, stored.Digest
			// The credentials service holds the start to this.
			if what := spec.Mismatch(readSpec(t, f.cloudFixture, fuID), task.Digest(before)); what != "" {
				t.Errorf("the daemon's own task is not its intent's: %s", what)
			}

			other := spec
			other.TaskDigest = orchestrator.Digest(task.Digest([]byte("x")))
			if err := launch(f.launcher(t), other); !errors.As(err, new(*orchestrator.ItemRefused)) || len(f.run.Executions()) != 0 {
				t.Fatalf("another digest: %v, %d executions", err, len(f.run.Executions()))
			}
			// A restarted daemon, twice: the same bytes, one execution.
			for range 2 {
				if err := launch(f.launcher(t), spec); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(rawTask(t, f, fuID), before) || len(f.run.Executions()) != 1 {
				t.Fatalf("%d executions, or the task was rewritten", len(f.run.Executions()))
			}
		})
	}
}

func TestIntentKindDaemonCommitsTheDigest(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	f.now = f.serverNow(t)
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{approvedItem("wi-1", f.now)},
	})
	d.tick.Launcher = f.launcher(t)
	if _, err := d.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := f.intent(t, "wi-1:1")
	raw, err := f.runStore(t, it.RunID).ReadFile(context.Background(), "task.json")
	if err != nil {
		t.Fatal(err)
	}
	if it.Kind != orchestrator.IntentRun || it.Base != "main" || string(it.TaskDigest) != task.Digest(raw) || len(f.run.Executions()) != 1 {
		t.Fatalf("%+v, %d executions", it, len(f.run.Executions()))
	}
}

// dyingPreparer stores the task and dies before its intent is committed.
type dyingPreparer struct {
	*orchestratorLauncher
	stop func()
}

func (p dyingPreparer) PrepareTask(ctx context.Context, spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	stored, err := p.orchestratorLauncher.PrepareTask(ctx, spec, runID)
	p.stop()
	return stored, err
}

func TestCrashBeforeTheIntentStartsOneRun(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	f.now = f.serverNow(t)
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{approvedItem("wi-1", f.now)},
	})
	ctx, cancel := context.WithCancel(context.Background())
	var orphan string
	d.tick.Launcher = dyingPreparer{f.launcher(t), cancel}
	mint := d.tick.Mint
	d.tick.Mint = func(at time.Time) (string, error) { id, err := mint(at); orphan = id; return id, err }
	_, _ = d.tick.Step(ctx)
	if s := f.state(t); len(s.Intents) != 0 || s.WorkItems[0].Phase != orchestrator.PhaseQueued || len(f.run.Executions()) != 0 {
		t.Fatalf("the crash left %+v, %d executions", s.Intents, len(f.run.Executions()))
	}
	if _, err := f.runStore(t, orphan).ReadTask(context.Background()); err != nil {
		t.Fatalf("the crash was staged before the task: %v", err)
	}
	d.tick.Launcher, d.tick.Mint = f.launcher(t), mint
	if _, err := d.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	it := f.intent(t, "wi-1:1")
	if it.RunID == orphan || len(f.run.Executions()) != 1 {
		t.Fatalf("%+v, %d executions", it, len(f.run.Executions()))
	}
	if _, err := f.runStore(t, orphan).ReadLaunch(context.Background()); !errors.Is(err, runstore.ErrNotFound) {
		t.Errorf("the run of no intent was launched: %v", err)
	}
}

// A launch refused for good writes its item itself. Before the intent is
// committed that write would move the node under the commit, every cycle.
func TestIntentKindRefusedBriefLeavesTheQueueGoing(t *testing.T) {
	ticket := func(t *testing.T, _ *issueFixture) orchestrator.WorkItem { return issueItem(t, 7, issueBody) }
	for name, tc := range map[string]struct {
		bad   func(*testing.T, *issueFixture) orchestrator.WorkItem
		phase orchestrator.Phase
		note  string
	}{
		"issue gone": {ticket, orchestrator.PhaseBlocked, "no longer in its repository"},
		"issue edited": {func(t *testing.T, f *issueFixture) orchestrator.WorkItem {
			f.service.put(7, issueTitle, "other text")
			return ticket(t, f)
		}, orchestrator.PhaseQueued, issueBodyChangedNote},
		"brief gone": {func(t *testing.T, f *issueFixture) orchestrator.WorkItem {
			w := longBriefItem(t, f)
			if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "briefs", w.BriefSHA256)); err != nil {
				t.Fatal(err)
			}
			return w
		}, orchestrator.PhaseBlocked, briefGoneNote},
	} {
		t.Run(name, func(t *testing.T) {
			f := newIssueFixture(t)
			d := f.running(t)
			bad := tc.bad(t, f)
			good := approvedItem("wi-2", time.Now().UTC().Add(-time.Hour))
			f.putState(t, orchestrator.State{
				SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
				Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{bad, good},
			})
			if _, err := d.tick.Step(context.Background()); err == nil || errors.Is(err, orchestrator.ErrStateMoved) {
				t.Errorf("the refusal reached nobody: %v", err)
			}
			for range 2 {
				if _, err := d.tick.Step(context.Background()); err != nil {
					t.Errorf("a later cycle: %v", err)
				}
			}
			w, it := f.item(t, bad.ID), f.intent(t, "wi-1:1")
			if w.Phase != tc.phase || !strings.Contains(w.Note, tc.note) || it.Outcome != orchestrator.OutcomeAbandoned || it.TaskDigest != "" {
				t.Errorf("the bad item is %s (%q), its attempt %+v", w.Phase, w.Note, it)
			}
			if tc.phase == orchestrator.PhaseQueued && w.Approved != nil {
				t.Error("the edited issue is still approved")
			}
			if g := f.item(t, good.ID); g.Phase != orchestrator.PhaseRunning || len(f.run.Executions()) != 1 {
				t.Errorf("the item behind it is %s, %d executions", g.Phase, len(f.run.Executions()))
			}
		})
	}
}

// The launcher that stored a task passes every check again when it starts it
// later: only the start right after the commit is JustStored.
func TestIntentKindReissueChecksAgain(t *testing.T) {
	ctx := context.Background()
	f := newLauncherFixture(t)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	spec := residentFieldSpec()
	spec.Kind, spec.PR, spec.External = orchestrator.IntentFollowUp, kindPR, ""
	l := &orchestratorFollowUpLauncher{base: f.launcher(t)}
	stored, err := l.PrepareFollowUp(ctx, orchestrator.FollowUpRequest{RunID: fuID, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	spec.Base, spec.TaskDigest = stored.Base, stored.Digest
	holdBranch(t, f, wallRunIDAt(0, "000100", "bbbb"))
	if err := l.LaunchFollowUp(ctx, orchestrator.FollowUpRequest{RunID: fuID, Spec: spec}); err == nil || !strings.Contains(err.Error(), "branch busy") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
	}

	f = newLauncherFixture(t)
	item := f.launcher(t)
	spec = residentFieldSpec()
	spec.Kind, spec.External, spec.Brief, spec.BriefSHA256 = orchestrator.IntentRun, "", newItemBrief(longBrief).brief, newItemBrief(longBrief).sha256
	if err := storeBriefs(ctx, item.env.bucket, []itemBrief{newItemBrief(longBrief)}); err != nil {
		t.Fatal(err)
	}
	if stored, err = item.PrepareTask(ctx, spec, fuID); err != nil {
		t.Fatal(err)
	}
	spec.Base, spec.TaskDigest = stored.Base, stored.Digest
	if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "briefs", spec.BriefSHA256)); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Launch(ctx, spec, fuID); !errors.Is(err, errBriefGone) || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v, %d executions", err, len(f.run.Executions()))
	}
}
