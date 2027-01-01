package orchestrator_test

//fugaro:labels orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
)

const (
	pieceRunA = "20261107-120000-aaaa"
	pieceRunB = "20261107-120000-bbbb"
)

// limitedState is wi-1 approved under limit at kindNow.
func limitedState(t *testing.T, version int, limit projectpolicy.RunsPerTask) orchestrator.State {
	t.Helper()
	s := stateWithAQueuedItem(t, kindNow)
	s.SchemaVersion = version
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0]))}},
		orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: kindNow, RunsPerTask: limit})
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func itemNow(t *testing.T, s orchestrator.State, id string) orchestrator.WorkItem {
	t.Helper()
	w, ok := s.Item(id)
	if !ok {
		t.Fatalf("no item %s", id)
	}
	return w
}

func left(w orchestrator.WorkItem) string {
	if w.RunsLeft == nil {
		return "none stored"
	}
	return fmt.Sprint(*w.RunsLeft)
}

// declare commits id's next run of one kind, which then ends with outcome; "" is
// left open. An own run starts from queued and ends failed.
func declare(t *testing.T, s orchestrator.State, id string, kind orchestrator.IntentKind, outcome orchestrator.Outcome) (orchestrator.State, error) {
	t.Helper()
	w := itemNow(t, s, id)
	intent := orchestrator.IntentID(id, w.Attempts+1)
	op := intentDeclareOp(intent, fmt.Sprintf("20261107-1%05d-%04x", w.Attempts, len(s.Intents)), orchestrator.SpecDigest(w), kindNow)
	it := op.WorkItem.Intent
	if s.SchemaVersion >= 10 {
		it.Kind, it.Base, it.TaskDigest = kind, "main", v10Digest
	}
	if kind != orchestrator.IntentRun {
		it.PR = 12
	}
	own := kind == orchestrator.IntentRun || kind == orchestrator.IntentFollowUp
	if own && w.Phase != orchestrator.PhaseQueued {
		op.WorkItem.Phase = ptr(orchestrator.PhaseQueued)
	}
	next, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, op)
	if err != nil || outcome == "" {
		return next, err
	}
	end := intentOutcomeOp(intent, outcome)
	if own {
		end.WorkItem.Phase = ptr(orchestrator.PhaseFailed)
	}
	return mustApply(t, next, orchestrator.Daemon, "d", kindNow, end), nil
}

func mustDeclare(t *testing.T, s orchestrator.State, id string, kind orchestrator.IntentKind) orchestrator.State {
	t.Helper()
	next, err := declare(t, s, id, kind, orchestrator.OutcomeFailed)
	if err != nil {
		t.Fatalf("a %s of %s: %v", kind, id, err)
	}
	return next
}

// inReview puts an item where a rebase, a review and a landing start.
func inReview(s orchestrator.State, id string) orchestrator.State {
	s = s.Clone()
	for i := range s.WorkItems {
		if s.WorkItems[i].ID == id {
			s.WorkItems[i].Phase = orchestrator.PhaseReview
		}
	}
	return s
}

func refusedAtTheLimit(err error) bool {
	return errors.Is(err, orchestrator.ErrActorNotAllowed) && strings.Contains(err.Error(), "covers no more runs")
}

func TestApprovalLimitIsTheSettingWhenApproved(t *testing.T) {
	for _, c := range []struct {
		setting projectpolicy.RunsPerTask
		want    string
	}{{5, "5"}, {1, "1"}, {50, "50"}, {0, "5"}, {-3, "5"}, {999, "5"}} {
		s := limitedState(t, 10, c.setting)
		if w := s.WorkItems[0]; left(w) != c.want || w.Approved.Attempts != 2 {
			t.Errorf("setting %d: %s runs left, %d attempts", c.setting, left(w), w.Approved.Attempts)
		}
	}
	// A plan's approval stores it too, and a new approval starts a new count.
	s := planState(t, kindNow, "demo", "wi-1")
	op := orchestrator.Op{Op: orchestrator.OpPlanApprove, PlanApprove: &orchestrator.PlanApproveOp{Node: "demo",
		Items: []orchestrator.PlanApproveItem{{ID: "wi-1", Digest: orchestrator.SpecDigest(s.WorkItems[0])}}}}
	for _, limit := range []projectpolicy.RunsPerTask{4, 3} {
		next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{op}},
			orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: kindNow, RunsPerTask: limit})
		if err != nil || left(next.WorkItems[0]) != fmt.Sprint(limit) {
			t.Fatalf("limit %d: %v, %s left", limit, err, left(next.WorkItems[0]))
		}
		s = next
	}
}

func TestApprovalLimitCountsEveryKindOfRun(t *testing.T) {
	s := inReview(mustDeclare(t, limitedState(t, 10, 5), "wi-1", orchestrator.IntentRun), "wi-1")
	for i, kind := range []orchestrator.IntentKind{orchestrator.IntentRebase, orchestrator.IntentReview, orchestrator.IntentJudge} {
		s = mustDeclare(t, s, "wi-1", kind)
		if got := left(s.WorkItems[0]); got != fmt.Sprint(3-i) {
			t.Errorf("after a %s %s runs are left, want %d", kind, got, 3-i)
		}
	}
	// A landing starts no run: it spends nothing, and the limit never stops it.
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentLand)
	if got := left(s.WorkItems[0]); got != "1" {
		t.Errorf("a landing left %s", got)
	}
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentReview)
	w := s.WorkItems[0]
	if left(w) != "0" || w.Approved != nil || w.SpentApprovalAt == nil || w.SpentApprovalBy != "owner" {
		t.Fatalf("the last run did not spend the approval: %+v", w)
	}
	for _, kind := range []orchestrator.IntentKind{orchestrator.IntentRebase, orchestrator.IntentReview, orchestrator.IntentJudge} {
		if _, err := declare(t, s, "wi-1", kind, ""); !refusedAtTheLimit(err) {
			t.Errorf("a %s past the limit: %v", kind, err)
		}
	}
	mustDeclare(t, s, "wi-1", orchestrator.IntentLand)
}

// The moves past the retry run under the approval the retry spent.
func TestApprovalLimitCoversRunsPastTheRetry(t *testing.T) {
	s := limitedState(t, 10, 4)
	for range 2 {
		s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	}
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentFollowUp)
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	if _, err := declare(t, s, "wi-1", orchestrator.IntentRun, ""); !refusedAtTheLimit(err) {
		t.Fatalf("a fifth run of four: %v", err)
	}
	// An edit takes the approval off, and putting the words back gives nothing.
	s = limitedState(t, 10, 5)
	for range 2 {
		s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	}
	brief := s.WorkItems[0].Brief
	for _, b := range []string{"something else", brief} {
		s = mustApply(t, s, orchestrator.Session, "s", kindNow, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = &b }))
	}
	if _, err := declare(t, s, "wi-1", orchestrator.IntentRun, ""); !refusedAtTheLimit(err) {
		t.Fatalf("a run after an edit: %v", err)
	}
}

func TestApprovalLimitBumpCounts(t *testing.T) {
	for _, old := range []bool{false, true} {
		s := bumpState(t, kindNow, 2)
		if old {
			s.WorkItems[0].RunsLeft = nil
		} else {
			*s.WorkItems[0].RunsLeft = 1
		}
		for n := 3; n <= 4; n++ {
			w := s.WorkItems[0]
			id := orchestrator.IntentID("wi-1", n)
			op := intentDeclareOp(id, fmt.Sprintf("20261107-10000%d-bbbb", n), orchestrator.SpecDigest(w), kindNow)
			op.WorkItem.Intent.PR, op.WorkItem.Intent.ReleaseBump = 12, []orchestrator.ReleaseBump{{Name: "java-api"}}
			op.WorkItem.Intent.PublicationInputs = bumpAction(s, kindNow).Spec.PublicationInputs
			next, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, op)
			if n == 4 && !old {
				if !refusedAtTheLimit(err) {
					t.Errorf("a bump past the limit: %v", err)
				}
				break
			}
			if err != nil {
				t.Fatalf("old %v, bump %d: %v", old, n, err)
			}
			s = mustApply(t, next, orchestrator.Daemon, "d", kindNow, intentOutcomeOp(id, orchestrator.OutcomeReleasePending))
		}
	}
}

func TestOldApprovalKeepsTwo(t *testing.T) {
	raised := func(s orchestrator.State) orchestrator.State {
		next, _ := orchestrator.Migrate(s.Clone())
		return next
	}
	first := mustDeclare(t, limitedState(t, 9, 5), "wi-1", orchestrator.IntentRun)
	for name, s := range map[string]orchestrator.State{
		"still at 9":              mustDeclare(t, first, "wi-1", orchestrator.IntentRun),
		"raised between its runs": mustDeclare(t, raised(first), "wi-1", orchestrator.IntentRun),
		"raised after them":       raised(mustDeclare(t, first, "wi-1", orchestrator.IntentRun)),
		"raised, then a rebase":   mustDeclare(t, inReview(raised(first), "wi-1"), "wi-1", orchestrator.IntentRebase),
	} {
		if left(s.WorkItems[0]) != "none stored" {
			t.Errorf("%s: %s", name, left(s.WorkItems[0]))
		}
		if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow); len(got) != 0 {
			t.Errorf("%s: the plan holds %+v", name, got)
		}
		if _, err := declare(t, s, "wi-1", orchestrator.IntentRun, ""); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("%s: a third run: %v", name, err)
		}
		if s.SchemaVersion >= 10 {
			if _, err := declare(t, inReview(s, "wi-1"), "wi-1", orchestrator.IntentReview, ""); !refusedAtTheLimit(err) {
				t.Errorf("%s: a review as a third run: %v", name, err)
			}
		}
	}
}

func TestBlindRetryStaysAtOne(t *testing.T) {
	for _, limit := range []projectpolicy.RunsPerTask{1, 2, 5, 50} {
		s := mustDeclare(t, limitedState(t, 10, limit), "wi-1", orchestrator.IntentRun)
		got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow)
		if limit == 1 {
			if len(got) != 0 {
				t.Errorf("limit 1: the plan holds %+v", got)
			}
			continue
		}
		if len(got) != 1 || got[0].Kind != orchestrator.ActionRetry {
			t.Fatalf("limit %d: the plan holds %+v, want the one retry", limit, got)
		}
		s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
		if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow); len(got) != 0 {
			t.Errorf("limit %d: a second retry is planned: %+v", limit, got)
		}
		if !s.NeedsPerson(s.WorkItems[0]) {
			t.Errorf("limit %d: the item asks nobody", limit)
		}
	}
}

func inheritOp(id, from string) orchestrator.Op {
	return orchestrator.Op{Op: orchestrator.OpWorkItemInherit, Inherit: &orchestrator.InheritOp{ID: id, From: from}}
}

// splitOp records that id was split at kindNow.
func splitOp(id string) orchestrator.Op {
	return upsertOp(id, func(op *orchestrator.WorkItemOp) {
		op.LastMove = &orchestrator.LastMove{Move: "split", At: kindNow}
	})
}

// pieceOp files one piece of wi-1.
func pieceOp(s orchestrator.State, id string) orchestrator.Op {
	p := s.WorkItems[0]
	title, brief := "piece "+id, "Do "+id+"."
	return upsertOp(id, func(op *orchestrator.WorkItemOp) {
		op.Title, op.Brief, op.Repo, op.Recipe, op.RigorTier = &title, &brief, &p.Repo, &p.Recipe, &p.RigorTier
	})
}

// splitState is wi-1 after one failed run of limit, blocked, with pieces a and b.
func splitState(t *testing.T, limit projectpolicy.RunsPerTask) orchestrator.State {
	t.Helper()
	s := mustDeclare(t, limitedState(t, 10, limit), "wi-1", orchestrator.IntentRun)
	return mustApply(t, s, orchestrator.Daemon, "d", kindNow,
		phaseOp("wi-1", ptr(orchestrator.PhaseQueued), nil), phaseOp("wi-1", ptr(orchestrator.PhaseBlocked), nil), splitOp("wi-1"),
		pieceOp(s, "a"), pieceOp(s, "b"), inheritOp("a", "wi-1"), inheritOp("b", "wi-1"))
}

func TestPiecesShareOneCount(t *testing.T) {
	s := splitState(t, 4)
	for _, id := range []string{"a", "b"} {
		w := itemNow(t, s, id)
		if w.SplitFrom != "wi-1" || w.RunsLeft != nil || w.Approved == nil || w.Approved.By != "owner" || !w.Approved.At.Equal(kindNow) {
			t.Fatalf("%s: %+v", id, w)
		}
	}
	// The parent's approval is its pieces' now.
	for _, a := range orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow) {
		if a.ItemID == "wi-1" {
			t.Fatalf("the parent runs beside its pieces: %+v", a)
		}
	}
	s = mustDeclare(t, s, "a", orchestrator.IntentRun)
	s = mustDeclare(t, s, "b", orchestrator.IntentRun)
	if got := left(itemNow(t, s, "wi-1")); got != "1" {
		t.Fatalf("%s left of 4 after 3 runs", got)
	}
	s = mustDeclare(t, s, "a", orchestrator.IntentRun)
	if w := itemNow(t, s, "b"); w.Approved != nil {
		t.Fatalf("b still has an approval with no run under it: %+v", w)
	}
	if _, err := declare(t, s, "b", orchestrator.IntentRun, ""); !refusedAtTheLimit(err) || !strings.Contains(err.Error(), "4 are committed") {
		t.Fatalf("a fifth run: %v", err)
	}
	// A person's approval of the piece itself is its own count.
	s = mustApply(t, s, orchestrator.Person, "owner", kindNow.Add(time.Hour), approveOp("b", orchestrator.SpecDigest(itemNow(t, s, "b"))))
	if left(itemNow(t, s, "b")) != "5" || left(itemNow(t, s, "wi-1")) != "0" {
		t.Fatalf("b has %s, wi-1 has %s", left(itemNow(t, s, "b")), left(itemNow(t, s, "wi-1")))
	}
}

// Two pieces are due in one cycle and one run is left: one starts, and the other
// goes to a person once.
func TestPiecesShareOneCountInOneCycle(t *testing.T) {
	now := kindNow.Add(time.Minute)
	h := newHarness(t, splitState(t, 2), now, pieceRunA, pieceRunB)
	h.step()
	if len(h.launcher.started) != 1 {
		t.Fatalf("%d runs started of the one left", len(h.launcher.started))
	}
	told := 0
	for range 3 {
		h.step()
	}
	for _, n := range h.sink.got {
		if n.Kind == orchestrator.NotifyRunsSpent {
			told++
		}
	}
	s := h.state()
	if w := itemNow(t, s, "b"); told != 1 || w.Phase != orchestrator.PhaseBlocked || len(h.launcher.started) != 1 {
		t.Fatalf("told %d times, %+v", told, w)
	}
}

func TestPiecesShareOneCountEndsWithTheParent(t *testing.T) {
	s := splitState(t, 5)
	s = mustApply(t, s, orchestrator.Person, "owner", kindNow, orchestrator.Op{Op: orchestrator.OpWorkItemCancel, Cancel: &orchestrator.CancelOp{ID: "wi-1", Reason: "not wanted"}})
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow); len(got) != 0 {
		t.Fatalf("pieces of a cancelled task start: %+v", got)
	}
}

// What takes the parent's approval off takes its pieces' too: no run of theirs
// can start, of a plan's or of the ladder's.
func TestPiecesLoseTheirApprovalWithTheParent(t *testing.T) {
	edit := upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Brief = ptr("Do something else.") })
	clear := upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.ClearApproval = ptr(true) })
	for name, op := range map[string]orchestrator.Op{"edited": edit, "taken back": clear} {
		s := mustApply(t, splitState(t, 5), orchestrator.Session, "owner", kindNow, op)
		for _, id := range []string{"a", "b"} {
			if w := itemNow(t, s, id); w.Approved != nil || left(w) != "0" {
				t.Errorf("%s: piece %s keeps %+v with %s left", name, id, w.Approved, left(w))
			}
			if _, err := declare(t, s, id, orchestrator.IntentRun, ""); err == nil {
				t.Errorf("%s: piece %s starts a run", name, id)
			}
		}
	}
}

func TestPieceWithoutItsApprovalHasNoRuns(t *testing.T) {
	s := mustDeclare(t, splitState(t, 5), "a", orchestrator.IntentRun)
	s = mustApply(t, s, orchestrator.Session, "owner", kindNow, upsertOp("a", func(op *orchestrator.WorkItemOp) { op.ClearApproval = ptr(true) }))
	if got := left(itemNow(t, s, "a")); got != "0" {
		t.Errorf("a piece nobody approves has %s runs of its parent's", got)
	}
	if itemNow(t, s, "b").Approved == nil || left(itemNow(t, s, "wi-1")) != "3" {
		t.Errorf("its sibling lost the approval too: %+v", s.WorkItems)
	}
	// The run it used still counts for the task.
	for range 3 {
		s = mustDeclare(t, s, "b", orchestrator.IntentRun)
	}
	if _, err := declare(t, s, "b", orchestrator.IntentRun, ""); !refusedAtTheLimit(err) || !strings.Contains(err.Error(), "5 are committed") {
		t.Errorf("a sixth run: %v", err)
	}
}

func TestOnlyASplitInherits(t *testing.T) {
	s := mustDeclare(t, limitedState(t, 10, 5), "wi-1", orchestrator.IntentRun)
	s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, pieceOp(s, "a"), splitOp("wi-1"))
	for _, class := range []orchestrator.Class{orchestrator.Person, orchestrator.Session, orchestrator.DecisionAgent} {
		if _, err := applyAs(t, s, class, "owner", kindNow, inheritOp("a", "wi-1")); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("a %s passed an approval on: %v", class, err)
		}
	}
	for _, doc := range []string{
		`{"base_rev":1,"ops":[{"op":"work_item_upsert","work_item":{"id":"a","split_from":"wi-1"}}]}`,
		`{"base_rev":1,"ops":[{"op":"work_item_upsert","work_item":{"id":"a","runs_left":50}}]}`,
		`{"base_rev":1,"ops":[{"op":"work_item_approve","approve":{"id":"a","spec_digest":"` + v10Digest + `","runs_left":50}}]}`,
	} {
		if _, err := orchestrator.DecodePatch([]byte(doc)); err == nil {
			t.Errorf("a patch may say %s", doc)
		}
	}
	for name, spoil := range map[string]func(p, w *orchestrator.WorkItem){
		"another repository":     func(_, w *orchestrator.WorkItem) { w.Repo = "owner/other" },
		"another recipe":         func(_, w *orchestrator.WorkItem) { w.Recipe = "hotfix" },
		"another rigor":          func(_, w *orchestrator.WorkItem) { w.RigorTier = "large" },
		"another context":        func(_, w *orchestrator.WorkItem) { w.Context = []string{"owner/secret"} },
		"another publication":    func(_, w *orchestrator.WorkItem) { w.Publish = []string{"java-api"} },
		"a piece that is done":   func(_, w *orchestrator.WorkItem) { w.Phase = orchestrator.PhaseDone },
		"a piece with a history": func(_, w *orchestrator.WorkItem) { w.Attempts = 1 },
		"a parent nobody approved": func(p, _ *orchestrator.WorkItem) {
			p.Approved = nil
		},
		"a parent nobody split":     func(p, _ *orchestrator.WorkItem) { p.LastMove = nil },
		"a parent edited since":     func(p, _ *orchestrator.WorkItem) { p.Brief = "more" },
		"a parent with no run left": func(p, _ *orchestrator.WorkItem) { p.RunsLeft = new(int) },
		"an old approval":           func(p, _ *orchestrator.WorkItem) { p.RunsLeft = nil },
		"a parent that is a piece":  func(p, _ *orchestrator.WorkItem) { p.SplitFrom = "gone" },
	} {
		s := s.Clone()
		spoil(&s.WorkItems[0], &s.WorkItems[1])
		if _, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, inheritOp("a", "wi-1")); !errors.Is(err, orchestrator.ErrActorNotAllowed) && !errors.Is(err, orchestrator.ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if s = mustApply(t, s, orchestrator.Daemon, "d", kindNow, inheritOp("a", "wi-1")); itemNow(t, s, "a").Approved == nil {
		t.Fatal("the split passed nothing on")
	}
	if _, err := applyAs(t, s, orchestrator.Daemon, "d", kindNow, inheritOp("a", "wi-1")); err == nil {
		t.Error("a piece took the approval twice")
	}
}

func TestApprovalLimitAsksAPersonOnce(t *testing.T) {
	now := kindNow.Add(time.Minute)
	failed := mustDeclare(t, limitedState(t, 10, 1), "wi-1", orchestrator.IntentRun)
	bump := bumpState(t, kindNow, 1)
	bump.WorkItems[0].RunsLeft = new(int)
	bump.WorkItems[0].Approved, bump.WorkItems[0].SpentApprovalAt, bump.WorkItems[0].SpentApprovalBy = nil, ptr(kindNow), "owner"
	for name, s := range map[string]orchestrator.State{"failed": failed, "a bump due": bump} {
		h := newHarness(t, s, now, pieceRunA)
		for range 3 {
			h.step()
		}
		w := h.state().WorkItems[0]
		if len(h.launcher.started) != 0 || w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "no runs left (1 used): approve it again") {
			t.Fatalf("%s: started %v, %+v", name, h.launcher.started, w)
		}
		if len(h.sink.got) != 1 || h.sink.got[0].Kind != orchestrator.NotifyRunsSpent || len([]rune(h.sink.got[0].Text)) > 140 {
			t.Fatalf("%s: told %+v", name, h.sink.got)
		}
		again := mustApply(t, h.state(), orchestrator.Person, "owner", now, approveOp("wi-1", orchestrator.SpecDigest(w)))
		if w := again.WorkItems[0]; left(w) != "5" || name == "a bump due" && w.Phase != orchestrator.PhaseReview {
			t.Errorf("%s: approved again: %+v", name, w)
		}
	}
	// An approval from before the limit is as it was.
	old := mustDeclare(t, mustDeclare(t, limitedState(t, 9, 5), "wi-1", orchestrator.IntentRun), "wi-1", orchestrator.IntentRun)
	old, _ = orchestrator.Migrate(old)
	h := newHarness(t, old, now)
	h.step()
	if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseFailed || len(h.sink.got) != 0 {
		t.Errorf("an old approval: %+v, %+v", w, h.sink.got)
	}
}

// Two queues that each ran one item under one approval: both runs count.
func TestApprovalLimitCountsBothQueuesRuns(t *testing.T) {
	s := limitedState(t, 10, 5)
	r := newMoveRig(t)
	for i, id := range []string{moveFrom, moveTo} {
		open := ""
		if id == moveTo {
			open = "failed"
		}
		mine, err := declare(t, s, "wi-1", orchestrator.IntentRun, orchestrator.Outcome(open))
		if err != nil {
			t.Fatal(err)
		}
		mine.Intents[0].RunID = []string{pieceRunA, pieceRunB}[i]
		mine.WorkItems[0].RunID = mine.Intents[0].RunID
		n := r.node(id, orchestrator.ShardState)
		at, etag, err := n.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		at.SchemaVersion, at.WorkItems, at.Intents, at.Rev = 10, mine.WorkItems, mine.Intents, at.Rev+1
		if err := n.Save(t.Context(), at, etag); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := orchestrator.MoveQueue(t.Context(), rtdbClient(t, r.f), moveFrom, moveTo, orchestrator.RoleOrchestrator, false); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w := itemNow(t, got, "wi-1"); left(w) != "3" || len(got.Intents) != 2 {
		t.Errorf("%s left after two runs of 5, %d intents", left(w), len(got.Intents))
	}
}

// Every release reads an approval of two attempts and no other, so the limit
// stays out of it: one that stored 5 there would cost it the whole node.
func TestApprovalLimitLeavesTheApprovalReadable(t *testing.T) {
	s := limitedState(t, 10, 5)
	raw, err := orchestrator.EncodeState(s)
	if err != nil || !strings.Contains(string(raw), `"attempts":2`) || !strings.Contains(string(raw), `"runs_left":5`) {
		t.Fatalf("%v\n%s", err, raw)
	}
	s.WorkItems[0].Approved.Attempts = 5
	if orchestrator.ValidateState(s) == nil {
		t.Error("an approval of 5 attempts is read")
	}
}

// Under an approval from before the limit a landing leaves the retry, and a
// rebase takes it: the item then asks a person, once.
func TestOldApprovalKeepsTwoWithARunBeside(t *testing.T) {
	for kind, retried := range map[orchestrator.IntentKind]bool{orchestrator.IntentLand: true, orchestrator.IntentRebase: false} {
		s := mustDeclare(t, limitedState(t, 9, 5), "wi-1", orchestrator.IntentRun)
		s, _ = orchestrator.Migrate(s)
		s = mustDeclare(t, inReview(s, "wi-1"), "wi-1", kind)
		s.WorkItems[0].Phase = orchestrator.PhaseFailed
		if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), kindNow); (len(got) == 1) != retried || s.NeedsPerson(s.WorkItems[0]) == retried {
			t.Errorf("after a %s: the plan holds %+v, needs a person %v", kind, got, s.NeedsPerson(s.WorkItems[0]))
		}
		if retried {
			continue
		}
		h := newHarness(t, s, kindNow.Add(time.Minute))
		h.step()
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || len(h.sink.got) != 1 {
			t.Errorf("after a %s: %+v, told %+v", kind, w, h.sink.got)
		}
	}
}

// The old ladder takes the last run: the item is blocked only once the ladder
// has read how that run ended, a restart included.
func TestApprovalLimitWaitsForTheLaddersLastRun(t *testing.T) {
	now := kindNow.Add(time.Minute)
	s := mustDeclare(t, limitedState(t, 10, 2), "wi-1", orchestrator.IntentRun)
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	s.WorkItems[0].RunsLeft = new(int)
	s.WorkItems[0].Escalation = rebased(now, headA, 1)
	h, l := ladderTick(t, s, now)
	running := reading(rigor.Pro, time.Hour, headA)
	running.Running = pieceRunA
	phase := func(want orchestrator.Phase, when string) {
		t.Helper()
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != want {
			t.Fatalf("%s: the item is %s (%s)", when, w.Phase, w.Note)
		}
	}
	l.reads["wi-1"] = running
	phase(orchestrator.PhaseFailed, "a restarted daemon")
	phase(orchestrator.PhaseFailed, "the run goes")
	l.readErr = errors.New("no answer")
	phase(orchestrator.PhaseFailed, "the run is unread")
	l.readErr, l.reads["wi-1"] = nil, reading(rigor.Pro, time.Hour, headA)
	phase(orchestrator.PhaseFailed, "the run ended")
	phase(orchestrator.PhaseBlocked, "the run was read")

	h, _ = ladderTick(t, s, now)
	h.tick.Ladder.Enabled = func() (bool, error) { return false, nil }
	phase(orchestrator.PhaseBlocked, "the ladder is off")
}

// The ladder itself starts the last run: what it read before that run says
// nothing about it.
func TestApprovalLimitWaitsForARunTheLadderStarts(t *testing.T) {
	now := kindNow.Add(time.Minute)
	s := mustDeclare(t, limitedState(t, 10, 3), "wi-1", orchestrator.IntentRun)
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	h, l := ladderTick(t, s, now, "20261108-120000-aaaa")
	l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
	h.step()
	if w := h.state().WorkItems[0]; len(l.launched) != 1 || *w.RunsLeft != 0 {
		t.Fatalf("the ladder launched %d, %d runs left", len(l.launched), *w.RunsLeft)
	}
	running := reading(rigor.Pro, time.Hour, headA)
	running.Running = l.launched[0].RunID
	l.reads["wi-1"] = running
	for range 2 {
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseFailed {
			t.Fatalf("the item is %s (%s) while its run goes", w.Phase, w.Note)
		}
	}
}

// An item waits a day for a ladder run nobody can read, and then a person is
// told, once.
func TestApprovalLimitStopsWaitingForAnUnreadRun(t *testing.T) {
	start := kindNow.Add(time.Minute)
	for name, unread := range map[string]func(*orchestrator.State, *ladderStub){
		"every read fails": func(_ *orchestrator.State, l *ladderStub) { l.readErr = errors.New("no answer") },
		"its question is resolved": func(s *orchestrator.State, l *ladderStub) {
			l.reads["wi-1"] = orchestrator.LadderReading{}
			at := start.Add(-time.Hour)
			s.Decisions = append(s.Decisions, orchestrator.Decision{ID: "wi-1-escalation", Question: "The ladder cannot read it.",
				WaitingOn: orchestrator.OnPerson, At: at, ResolvedAt: &at, Answer: "I saw it.", By: orchestrator.Person})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := mustDeclare(t, limitedState(t, 10, 2), "wi-1", orchestrator.IntentRun)
			s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
			s.WorkItems[0].RunsLeft = new(int)
			s.WorkItems[0].Escalation = rebased(start, headA, 1)
			l := &ladderStub{t: t, reads: map[string]orchestrator.LadderReading{}}
			unread(&s, l)
			h, _ := ladderTick(t, s, start)
			h.tick.Ladder = l.seams(escalation.DefaultThresholds())
			for _, hours := range []int{0, 12, 23} {
				h.tick.Now = clockAt(start.Add(time.Duration(hours) * time.Hour))
				h.step()
				if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseFailed {
					t.Fatalf("after %dh the item is %s (%s)", hours, w.Phase, w.Note)
				}
			}
			for _, hours := range []int{24, 25, 50} {
				h.tick.Now = clockAt(start.Add(time.Duration(hours) * time.Hour))
				h.step()
				if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseBlocked {
					t.Fatalf("after %dh the item is %s", hours, w.Phase)
				}
			}
			told := 0
			for _, n := range h.sink.got {
				if n.Kind == orchestrator.NotifyRunsSpent {
					told++
				}
			}
			if told != 1 {
				t.Errorf("a person was told %d times: %+v", told, h.sink.got)
			}
		})
	}
}

// A run that reads as going is waited for however long it goes.
func TestApprovalLimitWaitsOnForARunItCanRead(t *testing.T) {
	start := kindNow.Add(time.Minute)
	s := mustDeclare(t, limitedState(t, 10, 2), "wi-1", orchestrator.IntentRun)
	s = mustDeclare(t, s, "wi-1", orchestrator.IntentRun)
	s.WorkItems[0].RunsLeft = new(int)
	s.WorkItems[0].Escalation = rebased(start, headA, 1)
	h, l := ladderTick(t, s, start)
	running := reading(rigor.Pro, time.Hour, headA)
	running.Running = pieceRunA
	l.reads["wi-1"] = running
	for hours := 0; hours < 40; hours += 10 {
		h.tick.Now = clockAt(start.Add(time.Duration(hours) * time.Hour))
		h.step()
		if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseFailed {
			t.Fatalf("after %dh the item is %s (%s)", hours, w.Phase, w.Note)
		}
	}
}
