package orchestrator_test

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

var kindNow = time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)

var besideKinds = []orchestrator.IntentKind{orchestrator.IntentRebase, orchestrator.IntentReview, orchestrator.IntentJudge, orchestrator.IntentLand}

// preparing is a launcher, of items and of follow-ups, that stores tasks.
type preparing struct {
	steps   []string
	specs   []orchestrator.Spec
	refuse  error // what a prepare answers
	started error // what a launch answers
	base    string
}

func (p *preparing) prepare(spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	p.steps = append(p.steps, "prepare "+runID)
	p.specs = append(p.specs, spec)
	if p.refuse != nil {
		return orchestrator.StoredTask{}, p.refuse
	}
	return orchestrator.StoredTask{Base: cmp.Or(p.base, "release/1.2"), Digest: v10Digest}, nil
}

func (p *preparing) start(spec orchestrator.Spec, runID string) error {
	p.steps = append(p.steps, "start "+runID)
	p.specs = append(p.specs, spec)
	return p.started
}

func (p *preparing) PrepareTask(_ context.Context, spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	return p.prepare(spec, runID)
}

func (p *preparing) Launch(_ context.Context, spec orchestrator.Spec, runID string) (string, error) {
	return runID, p.start(spec, runID)
}

func (p *preparing) PrepareFollowUp(_ context.Context, req orchestrator.FollowUpRequest) (orchestrator.StoredTask, error) {
	return p.prepare(req.Spec, req.RunID)
}

func (p *preparing) LaunchFollowUp(_ context.Context, req orchestrator.FollowUpRequest) error {
	return p.start(req.Spec, req.RunID)
}

// starter commits into p's steps; fail is what every commit answers.
func (p *preparing) starter(t *testing.T, fail error) orchestrator.Starter {
	return orchestrator.Starter{
		Launcher: p, FollowUp: p, Mint: (&o6Mint{t: t, runs: []string{bumpRun}}).mint,
		Commit: func(context.Context, orchestrator.State) error { p.steps = append(p.steps, "commit"); return fail },
		Upstream: func(context.Context, string, []string) (*runstore.Record, error) {
			return nil, errors.New("no upstream is read here")
		},
	}
}

func besideAction(s orchestrator.State, kind orchestrator.IntentKind) orchestrator.Action {
	a := bumpAction(s, kindNow)
	a.Kind = orchestrator.ActionBeside
	a.Spec = orchestrator.Spec{ItemID: a.ItemID, Kind: kind, PR: 12, Engine: "fast"}
	return a
}

func launchAction(s orchestrator.State) orchestrator.Action {
	w := s.WorkItems[0]
	return orchestrator.Action{Kind: orchestrator.ActionLaunch, ItemID: w.ID, IntentID: orchestrator.IntentID(w.ID, 1), Attempt: 1,
		Spec: orchestrator.SpecOf(w), Digest: orchestrator.SpecDigest(w), ApprovalAt: kindNow}
}

func queuedState(t *testing.T) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, kindNow)
	s.WorkItems[0].DependsOn = nil
	return mustApply(t, s, orchestrator.Person, "owner", kindNow, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
}

// kindOp declares wi-1's next attempt of one kind.
func kindOp(s orchestrator.State, kind orchestrator.IntentKind) orchestrator.Op {
	w := s.WorkItems[0]
	op := intentDeclareOp(orchestrator.IntentID(w.ID, w.Attempts+1), bumpRun, orchestrator.SpecDigest(w), kindNow)
	it := op.WorkItem.Intent
	it.Kind, it.Engine, it.Base, it.TaskDigest = kind, "fast", "main", v10Digest
	if kind != orchestrator.IntentRun {
		it.PR = 12
	}
	return op
}

func besideState(t *testing.T, kind orchestrator.IntentKind) orchestrator.State {
	t.Helper()
	s := bumpState(t, kindNow, 1)
	return mustApply(t, s, orchestrator.Daemon, "d", kindNow, kindOp(s, kind))
}

func TestIntentKindBesideKeepsTheItem(t *testing.T) {
	for _, kind := range besideKinds {
		before := bumpState(t, kindNow, 2)
		s := mustApply(t, before, orchestrator.Daemon, "d", kindNow, kindOp(before, kind))
		w, was, it := s.WorkItems[0], before.WorkItems[0], s.Intents[2]
		if w.Phase != orchestrator.PhaseReview || w.RunID != was.RunID || w.Attempts != 3 {
			t.Errorf("%s: %+v", kind, w)
		}
		if it.Kind != kind || it.PR != 12 || it.Engine != "fast" || it.Base != "main" || it.TaskDigest != v10Digest {
			t.Errorf("%s: %+v", kind, it)
		}
	}
}

func TestIntentKindRules(t *testing.T) {
	review := bumpState(t, kindNow, 1)
	refused := func(name string, s orchestrator.State, kind orchestrator.IntentKind, change func(*orchestrator.IntentOp)) {
		t.Helper()
		op := kindOp(s, kind)
		change(op.WorkItem.Intent)
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, op); !errors.Is(err, orchestrator.ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	same := func(*orchestrator.IntentOp) {}
	refused("a run with a pull request", queuedState(t), orchestrator.IntentRun, func(i *orchestrator.IntentOp) { i.PR = 12 })
	refused("a follow-up without one", queuedState(t), orchestrator.IntentFollowUp, func(i *orchestrator.IntentOp) { i.PR = 0 })
	refused("an unknown kind", queuedState(t), "merge", same)
	for _, kind := range besideKinds {
		refused(string(kind)+" without a pull request", review, kind, func(i *orchestrator.IntentOp) { i.PR = 0 })
		refused(string(kind)+" from queued", queuedState(t), kind, same)
		refused(string(kind)+" with a release bump", review, kind, func(i *orchestrator.IntentOp) {
			i.ReleaseBump = []orchestrator.ReleaseBump{{Name: "java-api"}}
		})
		if kind != orchestrator.IntentLand {
			refused(string(kind)+" without its task", review, kind, func(i *orchestrator.IntentOp) { i.TaskDigest = "" })
			refused(string(kind)+" without its base", review, kind, func(i *orchestrator.IntentOp) { i.Base = "" })
		}
		old := review.Clone()
		old.SchemaVersion = orchestrator.HeldSchemaVersion
		refused(string(kind)+" at version 9", old, kind, same)

		blocked := mustApply(t, review, orchestrator.Daemon, "d", kindNow, phaseOp("wi-1", ptr(orchestrator.PhaseBlocked), nil))
		_, err := applyAs(t, blocked, orchestrator.Daemon, "d", kindNow, kindOp(blocked, kind))
		if (err == nil) != (kind == orchestrator.IntentJudge) {
			t.Errorf("%s from blocked: err = %v", kind, err)
		}
	}
	doc := `{"base_rev":1,"ops":[{"op":"work_item_upsert","work_item":{"id":"wi-1","intent":{"id":"wi-1:2","pr":12,"kind":"review","engine":"fast","base":"release/1.2","task_digest":"` + v10Digest + `"}}}]}`
	if err := compileSchema(t, "../../schemas/orchestrator-patch.schema.json").Validate(jsonValue(t, []byte(doc))); err != nil {
		t.Errorf("the patch schema refuses the fields: %v", err)
	}
}

func TestIntentKindTaskIsNamedOnce(t *testing.T) {
	s := queuedState(t)
	op := kindOp(s, orchestrator.IntentRun)
	op.WorkItem.Intent.Base, op.WorkItem.Intent.TaskDigest = "", ""
	s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, op)
	name := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1",
		Intent: &orchestrator.IntentOp{ID: "wi-1:1", Base: "main", TaskDigest: v10Digest}}}
	if _, err := applyAs(t, s, orchestrator.Session, "s", kindNow, name); err == nil {
		t.Error("a session named the task")
	}
	s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, name)
	if it := s.Intents[0]; it.Base != "main" || it.TaskDigest != v10Digest {
		t.Fatalf("%+v", it)
	}
	if _, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, name); !errors.Is(err, orchestrator.ErrIntentDeclared) {
		t.Errorf("named twice: %v", err)
	}
}

func TestIntentKindStartsTheStoredTask(t *testing.T) {
	recipes := map[orchestrator.IntentKind]string{
		orchestrator.IntentRebase: "rebase", orchestrator.IntentReview: "review-only", orchestrator.IntentJudge: "merge-judge",
	}
	want := []string{"prepare " + bumpRun, "commit", "start " + bumpRun}
	check := func(name string, s orchestrator.State, a orchestrator.Action, kind orchestrator.IntentKind, recipe string) {
		t.Helper()
		p := &preparing{}
		next, err := p.starter(t, nil).Start(context.Background(), s, a, kindNow)
		if err != nil || !slices.Equal(p.steps, want) {
			t.Fatalf("%s: %v, steps %q", name, err, p.steps)
		}
		it, spec := next.Intents[len(next.Intents)-1], p.specs[1]
		if it.Kind != kind || it.Base != "release/1.2" || it.TaskDigest != v10Digest {
			t.Errorf("%s: intent %+v", name, it)
		}
		if spec.Kind != kind || spec.TaskDigest != v10Digest || spec.Base != it.Base || spec.Engine != it.Engine || spec.PR != it.PR || spec.Recipe != recipe || spec.Title == "" || !spec.JustStored {
			t.Errorf("%s: spec %+v", name, spec)
		}
		if p.specs[0].TaskDigest != "" || p.specs[0].Recipe != recipe {
			t.Errorf("%s: prepared from %+v", name, p.specs[0])
		}
	}
	s := queuedState(t)
	check("run", s, launchAction(s), orchestrator.IntentRun, s.WorkItems[0].Recipe)
	s = bumpState(t, kindNow, 1)
	check("bump", s, bumpAction(s, kindNow), orchestrator.IntentFollowUp, s.WorkItems[0].Recipe)
	for kind, recipe := range recipes {
		check(string(kind), s, besideAction(s, kind), kind, recipe)
	}
	p := &preparing{}
	if _, err := p.starter(t, nil).Start(context.Background(), s, besideAction(s, orchestrator.IntentLand), kindNow); err == nil || len(p.steps) != 0 {
		t.Errorf("a landing started a run: %v, %q", err, p.steps)
	}
}

// The service of the release behind refuses a whole node for one new field.
func TestIntentKindWaitsForVersion10(t *testing.T) {
	for name, run := range map[string]func(orchestrator.State) orchestrator.Action{
		"run":  launchAction,
		"bump": func(s orchestrator.State) orchestrator.Action { return bumpAction(s, kindNow) },
	} {
		s := queuedState(t)
		if name == "bump" {
			s = bumpState(t, kindNow, 1)
		}
		s.SchemaVersion, s.WorkItems[0].RunsLeft = orchestrator.HeldSchemaVersion, nil
		p := &preparing{}
		next, err := p.starter(t, nil).Start(context.Background(), s, run(s), kindNow)
		if err != nil || !slices.Equal(p.steps, []string{"commit", "start " + bumpRun}) {
			t.Fatalf("%s: %v, steps %q", name, err, p.steps)
		}
		it := next.Intents[len(next.Intents)-1]
		if it.Kind != "" || it.Engine != "" || it.Base != "" || it.TaskDigest != "" || orchestrator.ValidateState(next) != nil {
			t.Errorf("%s: %+v", name, it)
		}
	}
	s := bumpState(t, kindNow, 1)
	s.SchemaVersion, s.WorkItems[0].RunsLeft = orchestrator.HeldSchemaVersion, nil
	p := &preparing{}
	if _, err := p.starter(t, nil).Start(context.Background(), s, besideAction(s, orchestrator.IntentReview), kindNow); err == nil || len(p.steps) != 0 {
		t.Errorf("a review at version 9: %v, %q", err, p.steps)
	}
}

func TestCrashBeforeTheIntentStartsNothing(t *testing.T) {
	gone := errors.New("the node moved")
	s := bumpState(t, kindNow, 1)
	for _, a := range []orchestrator.Action{bumpAction(s, kindNow), besideAction(s, orchestrator.IntentReview)} {
		p := &preparing{}
		next, err := p.starter(t, gone).Start(context.Background(), s, a, kindNow)
		if !errors.Is(err, gone) || !slices.Equal(p.steps, []string{"prepare " + bumpRun, "commit"}) || !reflect.DeepEqual(next, s) {
			t.Errorf("%s: %v, steps %q", a.Kind, err, p.steps)
		}
	}
	// The commit landed and its answer was lost: the re-issue passes every check.
	p := &preparing{}
	var landed orchestrator.State
	d := p.starter(t, nil)
	d.Commit = func(_ context.Context, s orchestrator.State) error { landed = s; return gone }
	if _, err := d.Start(context.Background(), s, bumpAction(s, kindNow), kindNow); !errors.Is(err, gone) {
		t.Fatal(err)
	}
	p.specs = nil
	reissue := orchestrator.Action{Kind: orchestrator.ActionReissue, ItemID: "wi-1", IntentID: "wi-1:2", RunID: bumpRun, Digest: landed.Intents[1].SpecDigest}
	if _, err := d.Start(context.Background(), landed, reissue, kindNow); err != nil || len(p.specs) != 1 || p.specs[0].JustStored || p.specs[0].TaskDigest == "" {
		t.Errorf("re-issue after a lost answer: %v, %+v", err, p.specs)
	}
	// An intent the patch layer refuses leaves no task behind.
	p = &preparing{}
	a := besideAction(s, orchestrator.IntentReview)
	a.ApprovalAt = kindNow.Add(time.Hour)
	if _, err := p.starter(t, nil).Start(context.Background(), s, a, kindNow); err == nil || len(p.steps) != 0 {
		t.Errorf("refused intent: %v, steps %q", err, p.steps)
	}
}

func TestIntentKindUnstoredTask(t *testing.T) {
	held := errors.New("the bucket is away")
	s := queuedState(t)
	p := &preparing{refuse: held}
	next, err := p.starter(t, nil).Start(context.Background(), s, launchAction(s), kindNow)
	if !errors.Is(err, held) || !slices.Equal(p.steps, []string{"prepare " + bumpRun, "commit"}) {
		t.Fatalf("%v, steps %q", err, p.steps)
	}
	if it := next.Intents[0]; it.TaskDigest != "" || it.Outcome != "" || next.WorkItems[0].Phase != orchestrator.PhaseRunning {
		t.Fatalf("%+v", it)
	}
	// The re-issue, also of an intent from before version 10, stores it first.
	old := next.Clone()
	old.Intents[0].Kind = ""
	for _, s := range []orchestrator.State{next, old} {
		p = &preparing{}
		reissue := orchestrator.Action{Kind: orchestrator.ActionReissue, ItemID: "wi-1", IntentID: "wi-1:1", RunID: bumpRun, Digest: s.Intents[0].SpecDigest}
		again, err := p.starter(t, nil).Start(context.Background(), s, reissue, kindNow)
		if err != nil || !slices.Equal(p.steps, []string{"prepare " + bumpRun, "commit", "start " + bumpRun}) || p.specs[1].TaskDigest != v10Digest {
			t.Fatalf("%v, steps %q", err, p.steps)
		}
		// Named now, so the next one builds nothing.
		p = &preparing{}
		if _, err := p.starter(t, nil).Start(context.Background(), again, reissue, kindNow); err != nil || !slices.Equal(p.steps, []string{"start " + bumpRun}) {
			t.Fatalf("%v, steps %q", err, p.steps)
		}
	}
	// A review whose task was not stored is not committed.
	s = bumpState(t, kindNow, 1)
	p = &preparing{refuse: held}
	if _, err := p.starter(t, nil).Start(context.Background(), s, besideAction(s, orchestrator.IntentReview), kindNow); !errors.Is(err, held) || !slices.Equal(p.steps, []string{"prepare " + bumpRun}) {
		t.Fatalf("%v, steps %q", err, p.steps)
	}
}

func TestJudgeRunNeverFinishesTheItem(t *testing.T) {
	for _, kind := range []orchestrator.IntentKind{orchestrator.IntentReview, orchestrator.IntentJudge} {
		for _, r := range []orchestrator.RunReport{
			{Outcome: orchestrator.OutcomeSucceeded},
			{Outcome: orchestrator.OutcomeSucceeded, PRNumber: 12, Ready: true},
			{Outcome: orchestrator.OutcomeFailed},
			{Outcome: orchestrator.OutcomeRefused},
			{Outcome: orchestrator.OutcomeCancelled},
		} {
			r.RunID, r.Started, r.Finished = bumpRun, true, true
			s := besideState(t, kind)
			next := foldBump(t, s, r)
			if got := next.Intents[1].Outcome; got != r.Outcome {
				t.Errorf("%s %s: recorded %q", kind, r.Outcome, got)
			}
			if !reflect.DeepEqual(next.WorkItems[0], s.WorkItems[0]) {
				t.Errorf("%s %s: the item moved: %+v", kind, r.Outcome, next.WorkItems[0])
			}
		}
	}
}

func TestJudgeRunNeverFinishesTheItemWhenRefused(t *testing.T) {
	s := besideState(t, orchestrator.IntentReview)
	p := &preparing{started: &orchestrator.ItemRefused{Err: errors.New("its stored task is not the one its intent names")}}
	next, err := p.starter(t, nil).Start(context.Background(), s, orchestrator.Action{Kind: orchestrator.ActionReissue, ItemID: "wi-1", IntentID: "wi-1:2", RunID: bumpRun, Digest: s.Intents[1].SpecDigest}, kindNow)
	if err != nil {
		t.Fatal(err)
	}
	if w := next.WorkItems[0]; w.Phase != orchestrator.PhaseReview || next.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("%+v %+v", w, next.Intents[1])
	}
}

// A run that never starts is re-issued, given up, and leaves the item in review.
func TestJudgeRunNeverFinishesTheItemOnADeadRun(t *testing.T) {
	for _, kind := range besideKinds[:3] {
		now := kindNow.Add(orchestrator.ClaimTTL + time.Minute)
		h := newSweep(t, newHarness(t, besideState(t, kind), now), now)
		h.tick.Executions = executions{}
		refused := errors.New("no such task")
		h.launcher.refuse = refused
		h.tick.FollowUp = &followUps{refuse: refused}
		h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return nil, errors.New("not read") }
		s := h.state()
		for range 20 {
			_ = h.cycle(time.Hour)
			if s = h.state(); s.Intents[1].Outcome != "" {
				break
			}
		}
		if s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
			t.Errorf("%s: the dead run was never given up: %+v", kind, s.Intents[1])
		}
		if w := s.WorkItems[0]; w.Phase != orchestrator.PhaseReview || w.RunID != bumpFirstRun {
			t.Errorf("%s: %+v", kind, w)
		}
		if h.mint.calls != 0 {
			t.Errorf("%s: the dead run started another", kind)
		}
	}
}

func TestIntentKindLandIsNeverLaunched(t *testing.T) {
	h := newHarness(t, besideState(t, orchestrator.IntentLand), kindNow.Add(orchestrator.ClaimTTL+time.Minute))
	h.step()
	s := h.state()
	if len(h.launcher.asked) != 0 || s.Intents[1].Outcome != "" || s.WorkItems[0].Phase != orchestrator.PhaseReview {
		t.Fatalf("asked %q, %+v", h.launcher.asked, s.Intents[1])
	}
}

func TestJudgeRunNeverFinishesTheItemAttempts(t *testing.T) {
	for _, kind := range besideKinds {
		s := besideState(t, kind)
		s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, intentOutcomeOp("wi-1:2", orchestrator.OutcomeFailed))
		if n := orchestrator.AttemptsUnder(s, "wi-1", kindNow); n != 1 {
			t.Errorf("%s: %d attempts are under the approval, want the item's own 1", kind, n)
		}
	}
}
