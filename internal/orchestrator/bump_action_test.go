package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	bumpFirstRun = "20261107-090000-aaaa"
	bumpRun      = "20261107-100000-bbbb"
)

// bumpState is an item in review with the given attempts of its own behind it,
// each succeeded; two spend the approval.
func bumpState(t *testing.T, now time.Time, attempts int) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, now)
	s.WorkItems[0].Context = []string{"owner/other"}
	up := s.WorkItems[0]
	up.ID, up.Context, up.DependsOn = "up", nil, nil
	up.Phase = orchestrator.PhaseDone
	s.WorkItems = append(s.WorkItems, up)
	s.WorkItems[0].PublicationsFrom = []string{"up:java-api"}
	digest := orchestrator.SpecDigest(s.WorkItems[0])
	s = mustApply(t, s, orchestrator.Person, "owner", now, approveOp("wi-1", digest))
	for n := 1; n <= attempts; n++ {
		run := bumpFirstRun
		if n > 1 {
			run = fmt.Sprintf("20261107-09000%d-aaaa", n)
			s = mustApply(t, s, orchestrator.Daemon, "d", now, phaseOp("wi-1", ptr(orchestrator.PhaseBlocked), nil))
			s = mustApply(t, s, orchestrator.Daemon, "d", now, phaseOp("wi-1", ptr(orchestrator.PhaseQueued), nil))
		}
		id := orchestrator.IntentID("wi-1", n)
		s = mustApply(t, s, orchestrator.Daemon, "d", now, intentDeclareOp(id, run, digest, now))
		s = mustApply(t, s, orchestrator.Daemon, "d", now, intentOutcomeOp(id, orchestrator.OutcomeSucceeded))
		s = mustApply(t, s, orchestrator.Daemon, "d", now, phaseOp("wi-1", ptr(orchestrator.PhaseReview), nil))
	}
	return s
}

func bumpAction(s orchestrator.State, now time.Time) orchestrator.Action {
	w := s.WorkItems[0]
	attempt := w.Attempts + 1
	spec := orchestrator.SpecOf(w)
	spec.PR = 12
	spec.ReleaseBump = []orchestrator.ReleaseBump{{Name: "java-api"}}
	spec.Context = []string{"owner/other", "owner/upstream"}
	spec.PublicationInputs = []orchestrator.PublicationInput{{Name: "java-api", Version: "1.2.0-abc", Run: "20261107-080000-cccc", Repo: "owner/upstream", PR: 7}}
	return orchestrator.Action{
		Kind: orchestrator.ActionBump, ItemID: w.ID, IntentID: orchestrator.IntentID(w.ID, attempt), Attempt: attempt,
		Spec: spec, Digest: orchestrator.SpecDigest(w), ApprovalAt: now,
	}
}

type followUps struct {
	got    []orchestrator.FollowUpRequest
	refuse error
}

func (f *followUps) LaunchFollowUp(_ context.Context, req orchestrator.FollowUpRequest) error {
	f.got = append(f.got, req)
	return f.refuse
}

// bumpStarter is a starter whose item launcher must never be asked.
func bumpStarter(t *testing.T, f orchestrator.FollowUpLauncher, items *o6Launcher) orchestrator.Starter {
	t.Helper()
	return orchestrator.Starter{
		Launcher: items, FollowUp: f, Mint: (&o6Mint{t: t, runs: []string{bumpRun}}).mint,
		Commit: func(context.Context, orchestrator.State) error { return nil },
		Upstream: func(context.Context, string, []string) (*runstore.Record, error) {
			return nil, errors.New("a bump reads no upstream")
		},
	}
}

func startBump(t *testing.T, s orchestrator.State, now time.Time, f *followUps) orchestrator.State {
	t.Helper()
	items := &o6Launcher{}
	next, err := bumpStarter(t, f, items).Start(context.Background(), s, bumpAction(s, now), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(items.asked) != 0 {
		t.Fatal("the item launcher was asked to start a bump")
	}
	return next
}

func TestBumpActionKeepsReview(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	f := &followUps{}
	next := startBump(t, bumpState(t, now, 1), now, f)
	w := next.WorkItems[0]
	if w.Phase != orchestrator.PhaseReview || w.RunID != bumpFirstRun {
		t.Fatalf("phase %s, run %s", w.Phase, w.RunID)
	}
	if len(f.got) != 1 || f.got[0].RunID != bumpRun || f.got[0].Spec.PR != 12 || len(f.got[0].Spec.ReleaseBump) != 1 || len(f.got[0].Spec.Context) != 2 {
		t.Fatalf("follow-ups asked: %+v", f.got)
	}
}

func TestBumpActionSpendsNoAttempt(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	next := startBump(t, bumpState(t, now, 1), now, &followUps{})
	w := next.WorkItems[0]
	if w.Approved == nil || w.SpentApprovalAt != nil {
		t.Fatalf("the bump spent the approval: %+v", w)
	}
	if n := orchestrator.AttemptsUnder(next, w.ID, now); n != 1 {
		t.Fatalf("%d attempts under the approval, want 1", n)
	}
	if n := orchestrator.LadderRuns(next, w); n != 0 {
		t.Fatalf("%d ladder runs, want 0", n)
	}
}

func TestBumpActionUnderSpentApproval(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := bumpState(t, now, 2)
	if s.WorkItems[0].Approved != nil {
		t.Fatal("the fixture's approval is not spent")
	}
	next := startBump(t, s, now, &followUps{})
	if w := next.WorkItems[0]; w.Approved != nil || w.Phase != orchestrator.PhaseReview || orchestrator.LadderRuns(next, w) != 0 {
		t.Fatalf("after the bump: %+v", w)
	}
}

// A failed bump is not the item's newest attempt: nothing retries it.
func TestBumpIntentNotNewestAttempt(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := startBump(t, bumpState(t, now, 1), now, &followUps{})
	s = mustApply(t, s, orchestrator.Daemon, "d", now, intentOutcomeOp("wi-1:2", orchestrator.OutcomeFailed))
	s = mustApply(t, s, orchestrator.Daemon, "d", now, phaseOp("wi-1", ptr(orchestrator.PhaseBlocked), nil))
	if got := orchestrator.Plan(s, orchestrator.RunView{}, orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}, now); len(got) != 0 {
		t.Fatalf("a failed bump was planned again: %+v", got)
	}
}

func TestBumpReissueUsesFollowUpLauncher(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := startBump(t, bumpState(t, now, 1), now, &followUps{})
	later := now.Add(orchestrator.ClaimTTL)
	a := onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}, later))
	if a.Kind != orchestrator.ActionReissue {
		t.Fatalf("planned %s", a.Kind)
	}

	items, f := &o6Launcher{}, &followUps{}
	if _, err := bumpStarter(t, f, items).Start(context.Background(), s, a, later); err != nil {
		t.Fatal(err)
	}
	if len(items.asked) != 0 || len(f.got) != 1 || f.got[0].RunID != bumpRun || f.got[0].Spec.PR != 12 {
		t.Fatalf("items %v, follow-ups %+v", items.asked, f.got)
	}

	if _, err := bumpStarter(t, nil, items).Start(context.Background(), s, a, later); err == nil || len(items.asked) != 0 {
		t.Fatalf("with no follow-up launcher: err %v, items %v", err, items.asked)
	}

	refused := &followUps{refuse: fmt.Errorf("%w: a run is going", orchestrator.ErrFollowUpRefused)}
	next, err := bumpStarter(t, refused, items).Start(context.Background(), s, a, later)
	if err != nil {
		t.Fatal(err)
	}
	if w := next.WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || w.Note == "" || next.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("after a refusal: %+v, intent %s", w, next.Intents[1].Outcome)
	}
}

func TestBumpActionRefusals(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	for name, spoil := range map[string]func(*orchestrator.State, *orchestrator.Action){
		"never approved": func(s *orchestrator.State, _ *orchestrator.Action) {
			s.WorkItems[0].Approved, s.WorkItems[0].SpentApprovalAt = nil, nil
		},
		"digest moved":    func(s *orchestrator.State, _ *orchestrator.Action) { s.WorkItems[0].Brief = "another" },
		"no pr":           func(_ *orchestrator.State, a *orchestrator.Action) { a.Spec.PR = 0 },
		"no release bump": func(_ *orchestrator.State, a *orchestrator.Action) { a.Spec.ReleaseBump = nil },
		"not in review": func(s *orchestrator.State, _ *orchestrator.Action) {
			s.WorkItems[0].Phase = orchestrator.PhaseBlocked
		},
		"pins nothing": func(_ *orchestrator.State, a *orchestrator.Action) { a.Spec.Context = nil },
	} {
		s := bumpState(t, now, 1)
		a := bumpAction(s, now)
		spoil(&s, &a)
		items, f := &o6Launcher{}, &followUps{}
		if _, err := bumpStarter(t, f, items).Start(context.Background(), s, a, now); err == nil || len(f.got)+len(items.asked) != 0 {
			t.Errorf("%s: err %v, started %d", name, err, len(f.got)+len(items.asked))
		}
	}

	s := bumpState(t, now, 1)
	items := &o6Launcher{}
	if _, err := bumpStarter(t, nil, items).Start(context.Background(), s, bumpAction(s, now), now); err == nil || len(items.asked) != 0 {
		t.Errorf("no follow-up launcher: err %v", err)
	}

	open := startBump(t, bumpState(t, now, 1), now, &followUps{})
	f := &followUps{}
	if _, err := bumpStarter(t, f, items).Start(context.Background(), open, bumpAction(open, now), now); err == nil || !strings.Contains(err.Error(), "has not reported") || len(f.got) != 0 {
		t.Errorf("a second bump over an open one: err %v, started %d", err, len(f.got))
	}
}

// The patch's intent carries pr and release_bump, and neither is re-declared.
func TestBumpActionPatchFields(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := startBump(t, bumpState(t, now, 1), now, &followUps{})
	for name, change := range map[string]func(*orchestrator.IntentOp){
		"pr":           func(i *orchestrator.IntentOp) { i.PR = 12 },
		"release_bump": func(i *orchestrator.IntentOp) { i.ReleaseBump = []orchestrator.ReleaseBump{{Name: "java-api"}} },
	} {
		op := intentOutcomeOp("wi-1:2", orchestrator.OutcomeFailed)
		change(op.WorkItem.Intent)
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", now, op); !errors.Is(err, orchestrator.ErrIntentDeclared) {
			t.Errorf("%s re-declared: %v", name, err)
		}
	}
	doc := `{"base_rev":1,"ops":[{"op":"work_item_upsert","work_item":{"id":"wi-1","intent":{"id":"wi-1:2","pr":12,"release_bump":[{"name":"java-api"}]}}}]}`
	if err := compileSchema(t, "../../schemas/orchestrator-patch.schema.json").Validate(jsonValue(t, []byte(doc))); err != nil {
		t.Errorf("the patch schema refuses the fields: %v", err)
	}
}

// A re-approval in review followed by a refused bump must not start the whole
// item again beside its open pull request, and neither does a later approval,
// which returns it to review (D4955).
func TestBumpActionRefusedUnderNewApproval(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := bumpState(t, now, 1)
	digest := s.WorkItems[0].Approved.SpecDigest
	again := now.Add(time.Minute)
	s = mustApply(t, s, orchestrator.Person, "owner", again, approveOp("wi-1", digest))
	a := bumpAction(s, again)
	refused := &followUps{refuse: fmt.Errorf("%w: a run is going", orchestrator.ErrFollowUpRefused)}
	s, err := bumpStarter(t, refused, &o6Launcher{}).Start(context.Background(), s, a, again)
	if err != nil || s.WorkItems[0].Phase != orchestrator.PhaseBlocked {
		t.Fatalf("err %v, item %+v", err, s.WorkItems[0])
	}
	caps := orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}
	if got := orchestrator.Plan(s, orchestrator.RunView{}, caps, again); len(got) != 0 {
		t.Fatalf("planned %+v", got)
	}
	later := now.Add(time.Hour)
	s = mustApply(t, s, orchestrator.Person, "owner", later, approveOp("wi-1", digest))
	if got := orchestrator.Plan(s, orchestrator.RunView{}, caps, later); len(got) != 0 || s.WorkItems[0].Phase != orchestrator.PhaseReview {
		t.Fatalf("a later approval: %s, planned %+v", s.WorkItems[0].Phase, got)
	}
}

// A follow-up the launcher cannot start yet is kept, and asked once a cycle.
func TestBumpActionBusyRetriesLater(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	busy := &followUps{refuse: fmt.Errorf("%w: a run is going", orchestrator.ErrFollowUpBusy)}
	items := &o6Launcher{}
	s, err := bumpStarter(t, busy, items).Start(context.Background(), bumpState(t, now, 1), bumpAction(bumpState(t, now, 1), now), now)
	if !errors.Is(err, orchestrator.ErrFollowUpBusy) {
		t.Fatalf("err = %v", err)
	}
	if w := s.WorkItems[0]; w.Phase != orchestrator.PhaseReview || w.Note != "" || s.Intents[1].Outcome != "" {
		t.Fatalf("item %+v, intent %+v", w, s.Intents[1])
	}

	h := newHarness(t, s, now)
	h.tick.FollowUp = busy
	h.tick.Upstream = bumpStarter(t, busy, items).Upstream
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }
	for i := 1; i <= 2; i++ {
		at = now.Add(time.Duration(i) * orchestrator.ClaimTTL)
		rep, err := h.tick.Step(context.Background())
		if err != nil || !errors.Is(rep.BusyErr, orchestrator.ErrFollowUpBusy) {
			t.Fatalf("cycle %d: err %v, busy %v", i, err, rep.BusyErr)
		}
		if len(busy.got) != i+1 || len(h.launcher.asked) != 0 {
			t.Fatalf("cycle %d: %d follow-ups asked, items %v", i, len(busy.got), h.launcher.asked)
		}
	}
}

// A re-approval before the bump started drops that attempt and keeps the item
// in review, so it is bumped again under the new approval and nothing else runs.
func TestBumpActionReapprovedBumpsAgain(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	caps := orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}
	for name, brief := range map[string]string{"same spec": "", "edited": "Move the sweep again."} {
		s := startBump(t, bumpState(t, now, 1), now, &followUps{})
		if brief != "" {
			s = mustApply(t, s, orchestrator.Person, "owner", now, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = &brief }))
		}
		again := now.Add(time.Minute)
		s = mustApply(t, s, orchestrator.Person, "owner", again, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))

		later := now.Add(orchestrator.ClaimTTL)
		a := onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, caps, later))
		s, err := bumpStarter(t, &followUps{}, &o6Launcher{}).Start(context.Background(), s, a, later)
		if err != nil {
			t.Fatal(err)
		}
		if w := s.WorkItems[0]; a.Kind != orchestrator.ActionAbandon || w.Phase != orchestrator.PhaseReview || s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
			t.Fatalf("%s: %s, item %+v", name, a.Kind, w)
		}
		if got := orchestrator.Plan(s, orchestrator.RunView{}, caps, later); len(got) != 0 {
			t.Fatalf("%s: planned %+v", name, got)
		}
		next := bumpAction(s, again)
		f := &followUps{}
		if _, err := bumpStarter(t, f, &o6Launcher{}).Start(context.Background(), s, next, later); err != nil || len(f.got) != 1 {
			t.Fatalf("%s: the bump under the new approval: %v", name, err)
		}
	}
}

// Another item's skip plans the node again; the busy bump is not asked twice.
func TestBumpActionBusyAskedOnceOverAReplan(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	busy := &followUps{refuse: fmt.Errorf("%w: a run is going", orchestrator.ErrFollowUpBusy)}
	s, _ := bumpStarter(t, busy, &o6Launcher{}).Start(context.Background(), bumpState(t, now, 1), bumpAction(bumpState(t, now, 1), now), now)
	other := s.WorkItems[1]
	other.ID, other.Phase, other.Context = "wi-2", orchestrator.PhaseQueued, []string{"owner/other@main"}
	other.PublicationsFrom = nil
	s.WorkItems = append(s.WorkItems, other)
	s = mustApply(t, s, orchestrator.Person, "owner", now, approveOp("wi-2", orchestrator.SpecDigest(other)))

	h := newHarness(t, s, now)
	h.tick.FollowUp = busy
	h.tick.Upstream = bumpStarter(t, busy, &o6Launcher{}).Upstream
	h.tick.Now = func() (time.Time, bool) { return now.Add(orchestrator.ClaimTTL), true }
	rep, err := h.tick.Step(context.Background())
	if err != nil || rep.PinErr == nil {
		t.Fatalf("err %v, pin %v: the cycle did not plan again", err, rep.PinErr)
	}
	if len(busy.got) != 2 {
		t.Fatalf("%d follow-ups asked, want the start and one re-issue", len(busy.got))
	}
}

// Only a bump, under a new approval of the item as it now is, is kept in review.
func TestBumpActionRecoveryOnlyKeepsAReapprovedBump(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	caps := orchestrator.Caps{MaxRunning: 5, MaxPerCycle: 5, SpawnPerMinute: 5, SpawnPerHour: 50, SpawnPerDay: 50}
	for name, spoil := range map[string]func(*orchestrator.State){
		"not a bump": func(s *orchestrator.State) { s.Intents[1].PR, s.Intents[1].ReleaseBump = 0, nil },
		"the approval is of another spec": func(s *orchestrator.State) {
			s.WorkItems[0].Brief = "another"
		},
	} {
		s := startBump(t, bumpState(t, now, 1), now, &followUps{})
		again := now.Add(time.Minute)
		s = mustApply(t, s, orchestrator.Person, "owner", again, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
		spoil(&s)
		later := now.Add(orchestrator.ClaimTTL)
		a := onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, caps, later))
		s, err := bumpStarter(t, &followUps{}, &o6Launcher{}).Start(context.Background(), s, a, later)
		if err != nil {
			t.Fatal(err)
		}
		if w := s.WorkItems[0]; a.Kind != orchestrator.ActionAbandon || w.Phase != orchestrator.PhaseBlocked {
			t.Errorf("%s: %s, item %s", name, a.Kind, w.Phase)
		}
	}
}

// A bump is a run in flight on an item in review: cancel names it.
func TestCancelDuringABumpNamesTheRun(t *testing.T) {
	now := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	s := startBump(t, bumpState(t, now, 1), now, &followUps{})
	_, err := applyAs(t, s, orchestrator.Session, "session:20261107-100000-abcd", now,
		cancelOp(s.WorkItems[0].ID, "stale"))
	if !errors.Is(err, orchestrator.ErrInvalid) || !strings.Contains(err.Error(), "fugaro cancel") {
		t.Fatalf("err = %v", err)
	}
}
