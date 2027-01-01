package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	landRunA = "20261107-090000-e1e1"
	landRunB = "20261107-090001-e2e2"
)

// landHost is the host, the run's record and the published policy as a test sets
// them. Its pull requests are merged only through merge.
type landHost struct {
	facts    map[string]orchestrator.LandFacts // by run
	policy   projectpolicy.LandingPolicy
	stopped  string
	reads    []string
	standing int
	merges   []orchestrator.LandMerge
	answer   gitprov.MergeOutcome
	err      error
	factsErr error
	// lands is whether a merge that is asked for happens, whatever it answers.
	lands bool
	// before runs ahead of the n-th read, from 1.
	before func(n int)
	// judging runs inside the n-th read of the policy, from 1.
	judging func(n int)
	// merging runs inside a merge.
	merging func()
	// review answers a verification, and asked is every review it was asked of.
	review func(orchestrator.ReviewAsk) (orchestrator.LandReview, error)
	asked  []orchestrator.ReviewAsk
	// judged answers for the judge's word, and judges is every time it was asked.
	judged func(orchestrator.ReviewAsk) (orchestrator.LandJudged, error)
	judges []orchestrator.ReviewAsk
	// drafts is every change of a draft that was asked for. drafting runs inside
	// one, and its error is the answer; stuck answers and changes nothing.
	drafts   []bool
	drafting func(draft bool) error
	stuck    bool
}

func (h *landHost) LandJudged(_ context.Context, ask orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
	h.judges = append(h.judges, ask)
	if h.judged != nil {
		return h.judged(ask)
	}
	return orchestrator.LandJudged{RunID: ask.RunID, HeadSHA: ask.HeadSHA, Base: ask.Base}, nil
}

func (h *landHost) SetDraft(_ context.Context, m orchestrator.LandMerge, draft bool) error {
	h.drafts = append(h.drafts, draft)
	if h.drafting != nil {
		if err := h.drafting(draft); err != nil {
			return err
		}
	}
	for run, f := range h.facts {
		switch pr := f.Read.PR; {
		case pr.Number != m.Number || h.stuck:
		case pr.State != gitprov.PROpen:
			return gitprov.ErrPRNotOpen
		case pr.HeadSHA != m.HeadSHA:
			return gitprov.ErrHeadMoved
		default:
			h.set(run, func(f *orchestrator.LandFacts) { f.Read.PR.Draft = draft })
		}
	}
	return nil
}

func (h *landHost) LandReview(_ context.Context, ask orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
	h.asked = append(h.asked, ask)
	if h.review != nil {
		return h.review(ask)
	}
	return orchestrator.LandReview{RunID: ask.RunID, HeadSHA: ask.HeadSHA, Base: ask.Base, Verdict: runstore.VerdictShip, Clean: true}, nil
}

func (h *landHost) LandFacts(_ context.Context, _, runID string) (orchestrator.LandFacts, error) {
	h.reads = append(h.reads, runID)
	if h.before != nil {
		h.before(len(h.reads))
	}
	return h.facts[runID], h.factsErr
}

func (h *landHost) LandStanding(context.Context, string) (projectpolicy.LandingPolicy, string, error) {
	h.standing++
	if h.judging != nil {
		h.judging(h.standing)
	}
	return h.policy, h.stopped, nil
}

func (h *landHost) Merge(_ context.Context, m orchestrator.LandMerge) (gitprov.MergeOutcome, error) {
	h.merges = append(h.merges, m)
	if h.merging != nil {
		h.merging()
	}
	for run, f := range h.facts {
		if h.lands && f.Read.PR.Number == m.Number {
			h.set(run, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
		}
	}
	return h.answer, h.err
}

func (h *landHost) set(run string, change func(*orchestrator.LandFacts)) {
	f := h.facts[run]
	change(&f)
	h.facts[run] = f
}

// landHarness is a daemon whose landings go to host.
type landHarness struct {
	*sweepHarness
	host *landHost
}

// landPR is what the host says of a pull request that passes every gate.
func landPR(run string, number int) orchestrator.LandFacts {
	f := landFacts()
	f.Read.PR.Number, f.Read.PR.SourceBranch = number, "fugaro/"+run+"--a-title"
	f.PushedAt = o6Now().Add(-time.Hour)
	return orchestrator.LandFacts{Outcome: f.Outcome, PushedHead: f.PushedHead, PushedAt: f.PushedAt, TestsPassed: true,
		Read: f.Read, Authors: f.Authors, SecurityRead: true}
}

// readyItem is an item in review whose run left its pull request ready.
func readyItem(id, run string) (orchestrator.WorkItem, orchestrator.Intent) {
	w, it := mergeReviewItem(id, mergeRepo, run, o6Now().Add(-2*time.Hour))
	it.Kind, it.Base = orchestrator.IntentRun, "main"
	return w, it
}

func landState(t *testing.T, items []orchestrator.WorkItem, intents []orchestrator.Intent) orchestrator.State {
	t.Helper()
	s := tickState(t, o6Now(), items, intents)
	s.SchemaVersion = orchestrator.SchemaVersion
	return s
}

func newLand(t *testing.T, s orchestrator.State) *landHarness {
	t.Helper()
	runs := make([]string, 9)
	for i := range runs {
		runs[i] = fmt.Sprintf("20261107-10000%d-f0f%d", i, i)
	}
	h := newSweep(t, newHarness(t, s, o6Now(), runs...), o6Now())
	host := &landHost{policy: projectpolicy.LandingInJob, answer: gitprov.MergeDone, lands: true,
		facts: map[string]orchestrator.LandFacts{landRunA: landPR(landRunA, 7), landRunB: landPR(landRunB, 8)}}
	h.tick.Land = orchestrator.LandSeams{Host: host, Policy: host.policy}
	h.tick.Audit = mustAudit(t, rtdbClient(t, h.db), h.clock.now)
	return &landHarness{h, host}
}

// oneReady is a daemon with one ready pull request.
func oneReady(t *testing.T) *landHarness {
	t.Helper()
	w, it := readyItem("wi-1", landRunA)
	return newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
}

func (h *landHarness) turn(d time.Duration) {
	h.t.Helper()
	if err := h.cycle(d); err != nil {
		h.t.Fatal(err)
	}
}

// wants holds the item to a phase and a landing step, and the host to a number
// of merges.
func (h *landHarness) wants(when, id string, phase orchestrator.Phase, step string, merges int) {
	h.t.Helper()
	s := h.state()
	for _, n := range h.tick.Nodes {
		s.WorkItems = append(s.WorkItems, shardState(h.t, n.(*orchestrator.Node)).WorkItems...)
	}
	w, _ := s.Item(id)
	got := ""
	if w.Landing != nil {
		got = w.Landing.Step
	}
	if w.Phase != phase || got != step || len(h.host.merges) != merges {
		h.t.Fatalf("%s: %s is %s at step %q after %d merges; want %s, %q and %d", when, id, w.Phase, got, len(h.host.merges), phase, step, merges)
	}
}

// landings are the landing intents of the state node.
func (h *landHarness) landings() []orchestrator.Intent {
	h.t.Helper()
	return slices.DeleteFunc(h.state().Intents, func(it orchestrator.Intent) bool { return it.Kind != orchestrator.IntentLand })
}

// asks holds the sweep to one open question that says each of says.
func (h *landHarness) asks(when string, says ...string) orchestrator.Decision {
	h.t.Helper()
	q := h.questions()
	if len(q) != 1 {
		h.t.Fatalf("%s: questions %+v, want one", when, q)
	}
	for _, s := range says {
		if !strings.Contains(q[0].Question, s) {
			h.t.Errorf("%s: %q does not say %q", when, q[0].Question, s)
		}
	}
	return q[0]
}

func TestLandMergesOnceAtTheHead(t *testing.T) {
	h := oneReady(t)
	h.host.merging = func() {
		w, _ := h.state().Item("wi-1")
		if w.Landing == nil || w.Landing.Step != orchestrator.LandStepMerge || len(h.landings()) != 1 {
			t.Errorf("the merge was asked for before its intent was committed: %+v", w.Landing)
		}
	}
	h.turn(0)
	h.wants("after one cycle", "wi-1", orchestrator.PhaseDone, "", 1)
	want := orchestrator.LandMerge{Repo: mergeRepo, Number: 7, HeadSHA: gateHead, Base: "main", Branch: "fugaro/" + landRunA + "--a-title"}
	if h.host.merges[0] != want {
		t.Errorf("merged %+v, want %+v", h.host.merges[0], want)
	}
	if len(h.host.reads) != 2 {
		t.Errorf("the host was read %d times, want once for the gates and once after the intent", len(h.host.reads))
	}
	if it := h.landings()[0]; it.Outcome != orchestrator.OutcomeSucceeded || it.RunID == landRunA || it.PR != 7 {
		t.Errorf("the intent is %+v", it)
	}
	path := mustPath(t, orchestrator.PathAudit)
	for _, transition := range []string{"land-gates", "land-merge", "land-end"} {
		if h.db.Value(path+"/"+orchestrator.EntryID(h.landings()[0].RunID, transition)) == nil {
			t.Errorf("no audit entry %s", transition)
		}
	}
	h.turn(time.Hour)
	h.wants("an hour later", "wi-1", orchestrator.PhaseDone, "", 1)
	if n := h.node().Counts.Landing; n != 0 {
		t.Errorf("health counts %d landings", n)
	}
}

// Nothing a person sees changes until the policy or a person says to land.
func TestLandMergesOnceAtTheHeadNotUnderManual(t *testing.T) {
	for name, set := range map[string]func(*landHarness){
		"manual":            func(h *landHarness) { h.tick.Land.Policy, h.host.policy = "", "" },
		"state version 9":   func(h *landHarness) {},
		"a teammate's item": func(h *landHarness) { h.tick.Caps.Approvers = []string{"somebody"} },
	} {
		w, it := readyItem("wi-1", landRunA)
		s := landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it})
		if name == "state version 9" {
			s.SchemaVersion, s.Intents[0].Kind, s.Intents[0].Base = orchestrator.HeldSchemaVersion, "", ""
		}
		h := newLand(t, s)
		set(h)
		rev := h.rev()
		for range 30 {
			h.turn(10 * time.Minute)
		}
		if h.rev() != rev || len(h.sink.got) != 0 || len(h.questions()) != 0 {
			t.Errorf("%s: revision %d of %d, told %+v, asked %+v", name, h.rev(), rev, h.sink.got, h.questions())
		}
		if len(h.host.reads)+h.host.standing+len(h.host.merges) != 0 {
			t.Errorf("%s: the host was asked", name)
		}
		if got := h.waiting("wi-1"); got.State != orchestrator.WaitReview {
			t.Errorf("%s: waiting %+v", name, got)
		}
	}
}

// Under manual a person's word lands the pull request at the head it names.
func TestLandMergesOnceAtTheHeadAPersonNamed(t *testing.T) {
	for head, merges := range map[string]int{gateHead: 1, gateOther: 0} {
		w, it := readyItem("wi-1", landRunA)
		w.Land = &orchestrator.LandWord{By: "owner@example.com", At: o6Now(), HeadSHA: head}
		h := newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
		h.tick.Land.Policy, h.host.policy = projectpolicy.LandingManual, projectpolicy.LandingManual
		h.turn(0)
		if len(h.host.merges) != merges {
			t.Errorf("a word for %.4s merged %d times", head, len(h.host.merges))
		}
		if merges == 0 {
			h.asks("a word for another head", "older commit")
		}
	}
}

// A daemon that died, or whose merge has no plain answer, asks the host first.
func TestLandMergesOnceAtTheHeadAfterACrash(t *testing.T) {
	begun := func(t *testing.T) *landHarness {
		w, it := readyItem("wi-1", landRunA)
		w.Landing = &orchestrator.Landing{Step: orchestrator.LandStepMerge, At: o6Now()}
		w.Attempts = 2
		land := it
		land.ID, land.RunID, land.Kind, land.PR, land.Outcome, land.At = "wi-1:2", landRunB, orchestrator.IntentLand, 7, "", o6Now()
		return newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it, land}))
	}
	t.Run("merged at the head", func(t *testing.T) {
		h := begun(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) {
			f.Read.PR.State, f.ReadErr = gitprov.PRMerged, gitprov.ErrPRNotOpen
		})
		h.turn(0)
		h.wants("after the restart", "wi-1", orchestrator.PhaseDone, "", 0)
		if h.landings()[0].Outcome != orchestrator.OutcomeSucceeded {
			t.Errorf("the landing ended %s", h.landings()[0].Outcome)
		}
	})
	t.Run("merged at another head", func(t *testing.T) {
		h := begun(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) {
			f.Read.PR.State, f.Read.PR.HeadSHA, f.ReadErr = gitprov.PRMerged, gateOther, gitprov.ErrPRNotOpen
		})
		h.turn(0)
		h.wants("after the restart", "wi-1", orchestrator.PhaseDone, "", 0)
		if h.landings()[0].Outcome != orchestrator.OutcomeCancelled {
			t.Errorf("another commit's merge counts as this landing: %s", h.landings()[0].Outcome)
		}
	})
	t.Run("still open", func(t *testing.T) {
		h := begun(t)
		h.turn(0)
		h.wants("after the restart", "wi-1", orchestrator.PhaseDone, "", 1)
		if len(h.landings()) != 1 {
			t.Errorf("%d landings, want the one that was begun", len(h.landings()))
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		h := begun(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read, f.ReadErr = gitprov.LandRead{}, errors.New("no answer") })
		h.turn(0)
		h.wants("while unread", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepMerge, 0)
	})
	t.Run("a person merged by hand", func(t *testing.T) {
		h := begun(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
		h.reader.reports = []orchestrator.RunReport{mergeReport(landRunA, 7)}
		h.tick.Merge = orchestrator.MergeWaitSeams{Log: &mergeLines{}, Reader: &mergeReader{
			open: map[string]map[int]bool{mergeRepo: {}}, states: map[string]orchestrator.MergeState{mergeKey(mergeRepo, 7): orchestrator.MergeMerged}}}
		h.turn(0)
		h.wants("after the merge read", "wi-1", orchestrator.PhaseDone, "", 0)
		if h.landings()[0].Outcome == "" {
			t.Error("the landing stays open on a finished item")
		}
	})
}

// A policy that went back to manual leaves the item in review, as it was.
func TestLandMergesOnceAtTheHeadUntilManualAgain(t *testing.T) {
	back := func(h *landHarness) {
		h.tick.Land.Policy, h.host.policy = projectpolicy.LandingManual, projectpolicy.LandingManual
		h.turn(11 * time.Minute)
		h.turn(time.Minute)
	}
	h := oneReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
	h.turn(0)
	h.wants("with a person", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	back(h)
	h.wants("with a person, under manual", "wi-1", orchestrator.PhaseReview, "", 0)
	if q := h.questions(); len(q) != 0 {
		t.Errorf("the question stays open: %+v", q)
	}

	h = oneReady(t)
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(0)
	back(h)
	h.wants("mid-merge, under manual", "wi-1", orchestrator.PhaseReview, "", 1)
	if it := h.landings()[0]; it.Outcome != orchestrator.OutcomeCancelled {
		t.Errorf("the landing ended %q", it.Outcome)
	}
}

func TestLandMergesOnceAtTheHeadWithNoPlainAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		lands  bool
		answer gitprov.MergeOutcome
		err    error
	}{
		"lost, and merged":    {true, "", errors.New("the answer was lost")},
		"already merged":      {true, gitprov.MergeAlready, nil},
		"started":             {false, gitprov.MergeStarted, nil},
		"lost, and not there": {false, "", errors.New("the answer was lost")},
	} {
		h := oneReady(t)
		h.host.lands, h.host.answer, h.host.err = tc.lands, tc.answer, tc.err
		h.turn(0)
		if tc.lands {
			h.wants(name, "wi-1", orchestrator.PhaseDone, "", 1)
			continue
		}
		h.wants(name, "wi-1", orchestrator.PhaseReview, orchestrator.LandStepMerge, 1)
		h.turn(2 * time.Minute)
		h.wants(name+", soon after", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepMerge, 1)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
		h.turn(2 * time.Minute)
		h.wants(name+", merged later", "wi-1", orchestrator.PhaseDone, "", 1)
	}
}

// Two daemons, each holding the node as it was before the other's write.
func TestLandMergesOnceAtTheHeadWithTwoDaemons(t *testing.T) {
	h := oneReady(t)
	other := *h.tick
	other.Store = mustNode(t, rtdbClient(t, h.db), nil)
	other.Land = orchestrator.LandSeams{Host: h.host, Policy: h.host.policy}
	h.host.judging = func(n int) {
		if n == 2 { // the first daemon has read the host, and not committed
			h.host.judging = nil
			if _, err := other.Step(context.Background()); err != nil {
				t.Error(err)
			}
		}
	}
	if err := h.cycle(0); !errors.Is(err, orchestrator.ErrStateMoved) {
		t.Errorf("the slower daemon ended as %v", err)
	}
	h.turn(time.Hour)
	h.wants("after both", "wi-1", orchestrator.PhaseDone, "", 1)
	if len(h.landings()) != 1 {
		t.Errorf("%d landings", len(h.landings()))
	}
}

func TestLandReachesPlanNodes(t *testing.T) {
	h := newLand(t, landState(t, nil, nil))
	w, it := readyItem("wi-1", landRunA)
	next := mergeDependent("wi-2", mergeRepo, []string{"wi-1"}, o6Now().Add(-time.Hour))
	plan := h.withShard(t, orchestrator.PlanShard("a-plan"), landState(t, []orchestrator.WorkItem{w, next}, []orchestrator.Intent{it}))
	h.turn(0)
	h.wants("in a plan's node", "wi-1", orchestrator.PhaseDone, "", 1)
	if w, _ := shardState(t, plan).Item("wi-2"); w.Phase != orchestrator.PhaseRunning {
		t.Errorf("what waited for the landing is %s in the same cycle", w.Phase)
	}
}

// Whatever changes between the gates and the merge stops the merge.
func TestLandHeadMoved(t *testing.T) {
	type change struct {
		name string
		set  func(*landHarness)
		step string
		asks int
	}
	for _, tc := range []change{
		{"the head", func(h *landHarness) {
			h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA, f.ReadErr = gateOther, gitprov.ErrHeadMoved })
		}, orchestrator.LandStepPerson, 1},
		{"the base branch", func(h *landHarness) {
			h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.Base = "release" })
		}, orchestrator.LandStepPerson, 1},
		{"the base's tip", func(h *landHarness) {
			h.host.set(landRunA, func(f *orchestrator.LandFacts) {
				f.Read.BaseSHA, f.Read.Conflict = gateHead, gitprov.LandConflictFound
			})
		}, orchestrator.LandStepPerson, 1},
		{"the kill switch or a hold", func(h *landHarness) { h.host.stopped = "a hold on the project" }, orchestrator.LandStepMerge, 0},
		{"the policy", func(h *landHarness) { h.host.policy = projectpolicy.LandingManual }, "", 0},
		{"a hold on the item", func(h *landHarness) {
			s, etag, err := h.node0().Load(context.Background())
			if err != nil {
				h.t.Fatal(err)
			}
			s = mustApply(h.t, s, orchestrator.Person, "owner", h.clock.at, upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Hold = ptr(true) }))
			if err := h.node0().Save(context.Background(), s, etag); err != nil {
				h.t.Fatal(err)
			}
		}, orchestrator.LandStepMerge, 0},
	} {
		h := oneReady(t)
		h.host.before = func(n int) {
			if n == 2 {
				tc.set(h)
			}
		}
		h.turn(0)
		h.wants(tc.name, "wi-1", orchestrator.PhaseReview, tc.step, 0)
		if got := len(h.questions()); got != tc.asks {
			t.Errorf("%s: %d questions, want %d", tc.name, got, tc.asks)
		}
		h.turn(5 * time.Minute)
		if len(h.host.merges) != 0 {
			t.Errorf("%s: merged five minutes later", tc.name)
		}
	}
}

// A head that moved goes to a person once, and lands by itself when it is back.
func TestLandHeadAwayAndBack(t *testing.T) {
	h := oneReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA, f.ReadErr = gateOther, gitprov.ErrHeadMoved })
	h.turn(0)
	h.wants("away", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	first := h.asks("away", "wi-1", "pull request 7", "not at the commit")
	for range 5 {
		h.turn(15 * time.Minute)
	}
	if again := h.asks("still away"); again.ID != first.ID || len(h.sink.got) != 1 {
		t.Errorf("asked again: %s then %s, told %d times", first.ID, again.ID, len(h.sink.got))
	}
	h.host.facts[landRunA] = landPR(landRunA, 7)
	h.turn(15 * time.Minute)
	h.wants("back", "wi-1", orchestrator.PhaseDone, "", 1)
	if q := h.questions(); len(q) != 0 {
		t.Errorf("the question stays open: %+v", q)
	}
}

func TestLandOneAtATime(t *testing.T) {
	a, ia := readyItem("wi-1", landRunA)
	b, ib := readyItem("wi-2", landRunB)
	h := newLand(t, landState(t, []orchestrator.WorkItem{a}, []orchestrator.Intent{ia}))
	h.withShard(t, orchestrator.PlanShard("a-plan"), landState(t, []orchestrator.WorkItem{b}, []orchestrator.Intent{ib}))
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(0)
	h.turn(2 * time.Minute)
	h.wants("while the first is not settled", "wi-2", orchestrator.PhaseReview, "", 1)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
	h.host.lands, h.host.answer = true, gitprov.MergeDone
	h.turn(2 * time.Minute)
	h.wants("after it", "wi-1", orchestrator.PhaseDone, "", 2)
	h.wants("after it", "wi-2", orchestrator.PhaseDone, "", 2)
}

func TestLandLabelFailureKeepsDone(t *testing.T) {
	h := oneReady(t)
	lines := &mergeLines{}
	h.tick.Labels = orchestrator.LabelSeams{Labelers: noLabelers{}, PRs: landPRs{}, Log: lines}
	h.turn(0)
	h.wants("the cycle its label failed", "wi-1", orchestrator.PhaseDone, "", 1)
	tried := len(lines.lines)
	h.turn(time.Minute)
	h.wants("the next", "wi-1", orchestrator.PhaseDone, "", 1)
	if tried == 0 || len(lines.lines) <= tried {
		t.Errorf("the label was not tried again: %d then %d lines", tried, len(lines.lines))
	}
}

type landPRs struct{}

func (landPRs) PRNumber(context.Context, string) (int, bool, error) { return 7, true, nil }

func TestLandHostRefusal(t *testing.T) {
	h := oneReady(t)
	h.host.lands, h.host.answer = false, ""
	h.host.err = fmt.Errorf("%w: At least 1 approving review is required", gitprov.ErrMergeRefused)
	h.turn(0)
	h.wants("refused", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepRefused, 1)
	q := h.asks("refused", "At least 1 approving review is required", "try again")
	if got := h.landings()[0].Outcome; got != orchestrator.OutcomeRefused {
		t.Errorf("the landing ended %s", got)
	}
	for range 5 {
		h.turn(time.Hour)
	}
	h.wants("five hours later", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepRefused, 1)
	h.asks("five hours later")
	h.host.lands, h.host.answer, h.host.err = true, gitprov.MergeDone, nil
	h.clock.at = h.clock.at.Add(time.Minute)
	h.answer(q.ID)
	h.turn(time.Minute)
	h.wants("once answered", "wi-1", orchestrator.PhaseDone, "", 2)
}

// The host may refuse a merge only because somebody was faster.
func TestLandHostRefusalOfAMergedOne(t *testing.T) {
	h := oneReady(t)
	h.host.answer, h.host.err = "", fmt.Errorf("%w: not mergeable", gitprov.ErrMergeRefused)
	h.turn(0)
	h.wants("merged meanwhile", "wi-1", orchestrator.PhaseDone, "", 1)
}

func TestLandMintRateLimitWaits(t *testing.T) {
	h := oneReady(t)
	h.host.lands, h.host.answer = false, ""
	h.host.err = fmt.Errorf("no merge token: %w", httpjson.NewServiceAnswer(http.StatusServiceUnavailable, nil, []byte(`{"reason":"rate-limited"}`)))
	for range 12 {
		h.turn(5 * time.Minute)
	}
	if q := h.questions(); len(q) != 0 {
		t.Errorf("a rate limit asked a person: %+v", q)
	}
	if n := len(h.host.merges); n < 2 || n > 7 {
		t.Errorf("%d merges were asked for in an hour", n)
	}
	h.wants("rate limited", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepMerge, len(h.host.merges))
	for range 30 {
		h.turn(time.Hour)
	}
	h.asks("after a day")
	h.host.lands, h.host.answer, h.host.err = true, gitprov.MergeDone, nil
	h.turn(time.Hour)
	h.wants("once it lifts", "wi-1", orchestrator.PhaseDone, "", len(h.host.merges))

	h = oneReady(t)
	h.host.lands, h.host.answer = false, ""
	h.host.err = fmt.Errorf("%w: the App lacks a permission", gitprov.ErrMergeRefused)
	h.turn(0)
	h.asks("a missing permission", "lacks a permission")
}

func TestTriageSkipsLandingItems(t *testing.T) {
	for policy, triaged := range map[projectpolicy.LandingPolicy]int{projectpolicy.LandingInJob: 0, projectpolicy.LandingManual: 1} {
		h := oneReady(t)
		h.tick.Land.Policy, h.host.policy = policy, policy
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Conflict = gitprov.LandConflictComputing })
		stub := &triageStub{}
		h.tick.Triage = orchestrator.TriageSeams{Read: stub, Act: stub, Log: stub}
		h.turn(10 * 24 * time.Hour)
		if len(stub.targets) != triaged {
			t.Errorf("%s: triaged %d runs, want %d", policy, len(stub.targets), triaged)
		}
	}
}

func TestSweepLandingDeadline(t *testing.T) {
	type F = orchestrator.LandFacts
	later := func(f *F) { f.PushedAt = o6Now().Add(100 * time.Hour) }
	for _, tc := range []struct {
		name string
		set  func(*F)
		// asks is how long it takes until a person is asked.
		asks time.Duration
		says string
	}{
		{"a conflict", func(f *F) { f.Read.Conflict = gitprov.LandConflictFound }, 0, "conflicts"},
		{"a failing check", func(f *F) { f.Read.Checks = gitprov.LandChecksFail }, 0, "check fails"},
		{"an unreadable pull request", func(f *F) { f.Read, f.ReadErr = gitprov.LandRead{}, errors.New("gone") }, 30 * time.Minute, "could not be read"},
		{"a read in part", func(f *F) { f.ReadErr = errors.New("gone") }, 30 * time.Minute, "could not be read"},
		{"no outcome in the record", func(f *F) { f.Outcome = "" }, 30 * time.Minute, "how it ended"},
		{"a conflict never computed", func(f *F) { f.Read.Conflict = gitprov.LandConflictComputing }, 30 * time.Minute, "conflicts"},
		{"reviews unknown", func(f *F) { f.Read.Reviews = "" }, 30 * time.Minute, "required reviews"},
		{"checks unknown", func(f *F) { f.Read.Checks = "" }, 30 * time.Minute, "could not be read"},
		{"a push from the future", later, 30 * time.Minute, "just pushed"},
		{"a check that never ends", func(f *F) { f.Read.Checks, f.Read.ChecksMoving = gitprov.LandChecksPending, true }, 24 * time.Hour, "still running"},
	} {
		h := oneReady(t)
		h.host.set(landRunA, tc.set)
		h.turn(0)
		for waited := time.Duration(0); waited < tc.asks; waited += 10 * time.Minute {
			if q := h.questions(); len(q) != 0 {
				t.Fatalf("%s: asked after %s: %q", tc.name, waited, q[0].Question)
			}
			h.turn(10 * time.Minute)
		}
		q := h.asks(tc.name, tc.says)
		for range 8 {
			h.turn(10 * time.Minute)
		}
		if again := h.asks(tc.name + ", later"); again.ID != q.ID || len(h.sink.got) != 1 {
			t.Errorf("%s: asked %s then %s, told %d times", tc.name, q.ID, again.ID, len(h.sink.got))
		}
		if len(h.host.merges) != 0 {
			t.Errorf("%s: merged", tc.name)
		}
	}
}

// A merge nobody can confirm goes to a person after the landing deadline.
func TestSweepLandingDeadlineOfAMerge(t *testing.T) {
	h := oneReady(t)
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(0)
	h.turn(10 * time.Minute)
	if q := h.questions(); len(q) != 0 {
		t.Fatalf("asked before the deadline: %+v", q)
	}
	h.turn(5 * time.Minute)
	h.asks("after it", "has not finished merging")
}

// Time under a hold is nobody's delay.
func TestSweepLandingDeadlineUnderAHold(t *testing.T) {
	h := oneReady(t)
	h.host.stopped = "a hold on the project"
	for range 20 {
		h.turn(time.Hour)
	}
	if got := h.waiting("wi-1"); got.Overdue || got.HeldBy != "a hold on the project" || len(h.questions()) != 0 || len(h.host.reads) != 0 {
		t.Errorf("waiting %+v, questions %+v, %d host reads", got, h.questions(), len(h.host.reads))
	}
}

func TestSweepLandingDeadlineOfACancelledUpstream(t *testing.T) {
	w, it := readyItem("wi-1", landRunA)
	w.DependsOn = []string{"wi-0"}
	w = o6ApprovedBy(w, w.Approved.At)
	it.SpecDigest = orchestrator.SpecDigest(w)
	up := workItemOf("wi-0")
	up.Phase = orchestrator.PhaseCancelled
	h := newLand(t, landState(t, []orchestrator.WorkItem{up, w}, []orchestrator.Intent{it}))
	h.turn(0)
	h.asks("at once", "wi-0", "cancelled")
}

// An outage is the breaker's to count, and one item's trouble is its own.
func TestSweepLandingDeadlineInAnOutage(t *testing.T) {
	a, ia := readyItem("wi-1", landRunA)
	b, ib := readyItem("wi-2", landRunB)
	a.Repo = "owner/other"
	a = o6ApprovedBy(a, a.Approved.At)
	ia.SpecDigest = orchestrator.SpecDigest(a)
	h := newLand(t, landState(t, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ia, ib}))
	h.host.set(landRunA, func(f *orchestrator.LandFacts) {
		f.Read, f.ReadErr = gitprov.LandRead{}, &httpjson.StatusError{Status: http.StatusBadGateway}
	})
	br := &orchestrator.Breakers{Now: func() time.Time { return h.clock.at }, Forge: func(repo string) orchestrator.Dependency {
		if repo == mergeRepo {
			return orchestrator.DepBitbucket
		}
		return orchestrator.DepGitHub
	}}
	h.tick.Breakers, h.tick.Land.Host = br, br.Land(h.host)
	h.turn(0)
	h.wants("the other repository", "wi-2", orchestrator.PhaseDone, "", 1)
	for range 12 {
		h.turn(10 * time.Minute)
	}
	if got := h.waiting("wi-1"); got.Overdue || !strings.Contains(got.HeldBy, "breaker") || len(h.questions()) != 0 {
		t.Errorf("waiting %+v, questions %+v", got, h.questions())
	}
	if len(br.Snapshot()) != 1 {
		t.Errorf("breakers %+v", br.Snapshot())
	}
}

// restart is a new daemon over the same nodes.
func (h *landHarness) restart() {
	old := h.tick
	h.tick = &orchestrator.Tick{Store: old.Store, Runs: old.Runs, Launcher: old.Launcher, Mint: old.Mint, Caps: old.Caps, Now: old.Now,
		Notifier: old.Notifier, SweepStore: old.SweepStore, Audit: old.Audit, Land: orchestrator.LandSeams{Host: h.host, Policy: old.Land.Policy}}
}

// unreadSweep fails its reads while down.
type unreadSweep struct {
	orchestrator.SweepStore
	down bool
}

func (s *unreadSweep) LoadSweep(ctx context.Context) (orchestrator.Sweep, error) {
	if s.down {
		return orchestrator.Sweep{}, errors.New("no answer")
	}
	return s.SweepStore.LoadSweep(ctx)
}

// The step is on the state node and its reason only in the health node, so the
// cycle that writes the one may not write the other.
func TestLandHostRefusalWhoseReasonIsLost(t *testing.T) {
	lose := map[string]func(*landHarness){
		"a crash before the health write": func(h *landHarness) {
			if _, err := h.tick.Step(context.Background()); err != nil {
				h.t.Fatal(err)
			}
			h.restart()
		},
		"the sweep's state unread": func(h *landHarness) {
			h.restart()
			store := &unreadSweep{h.tick.SweepStore, true}
			h.tick.SweepStore = store
			h.turn(0)
			store.down = false
		},
		"another item's launch ends the cycle": func(h *landHarness) {
			h.launcher.refuse = errors.New("the platform is broken")
			if h.cycle(0) == nil {
				h.t.Fatal("the launch ended no cycle")
			}
			h.launcher.refuse = nil
		},
	}
	for name, lost := range lose {
		for step, set := range map[string]func(*landHarness){
			orchestrator.LandStepRefused: func(h *landHarness) {
				h.host.lands, h.host.err = false, fmt.Errorf("%w: a review is required", gitprov.ErrMergeRefused)
			},
			orchestrator.LandStepPerson: func(h *landHarness) {
				h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
			},
		} {
			w, it := readyItem("wi-1", landRunA)
			items := []orchestrator.WorkItem{w}
			if name == "another item's launch ends the cycle" {
				items = append(items, o6Item("wi-new", orchestrator.PhaseQueued, o6Now().Add(-time.Hour)))
			}
			h := newLand(t, landState(t, items, []orchestrator.Intent{it}))
			set(h)
			lost(h)
			merges := len(h.host.merges)
			h.wants(name, "wi-1", orchestrator.PhaseReview, step, merges)
			// Nothing can be read any more, so only what is stored can ask.
			h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.ReadErr = errors.New("no answer") })
			for range 8 {
				h.turn(5 * time.Minute)
			}
			q := h.asks(name+", "+step, "wi-1")
			told := 0
			for _, n := range h.sink.got {
				if n.Subject == q.ID {
					told++
				}
			}
			if told != 1 {
				t.Errorf("%s, %s: told %d times", name, step, told)
			}
			h.host.facts[landRunA] = landPR(landRunA, 7)
			h.host.lands, h.host.err = true, nil
			h.clock.at = h.clock.at.Add(time.Minute)
			h.answer(q.ID)
			h.turn(time.Minute)
			h.wants(name+", answered", "wi-1", orchestrator.PhaseDone, "", len(h.host.merges))
		}
	}
}

// A question from the merge step, answered, says nothing of the refusal after it.
func TestLandHostRefusalLostAfterAnAnsweredQuestion(t *testing.T) {
	h := oneReady(t)
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(0)
	h.turn(15 * time.Minute)
	h.answer(h.asks("unfinished").ID)
	h.host.answer, h.host.err = "", fmt.Errorf("%w: a review is required", gitprov.ErrMergeRefused)
	h.clock.at = h.clock.at.Add(10 * time.Minute)
	if _, err := h.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.turn(time.Minute)
	h.wants("refused", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepRefused, len(h.host.merges))
	h.asks("refused", "host refused the merge")
}

// A failed read is no new reason: the question a person has stays the one it is.
func TestLandHeadMovedThenUnreadKeepsItsQuestion(t *testing.T) {
	h := oneReady(t)
	moved := func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA, f.ReadErr = gateOther, gitprov.ErrHeadMoved }
	h.host.set(landRunA, moved)
	h.turn(0)
	first := h.asks("moved")
	for i := range 12 {
		h.host.factsErr = nil
		if i%2 == 0 {
			h.host.factsErr = errors.New("no answer")
		}
		h.turn(10 * time.Minute)
		if q := h.asks("read again"); q.ID != first.ID {
			t.Fatalf("read %d: asked %s after %s", i, q.ID, first.ID)
		}
	}
	// Another landing, or a hold, is no new reason either.
	h.host.factsErr = nil
	h.host.facts[landRunA] = landPR(landRunA, 7)
	h.host.judging = func(n int) {
		if n%2 == 0 {
			h.host.stopped = "a hold on the project"
		}
	}
	h.turn(10 * time.Minute)
	if q := h.asks("held between the gates and the merge"); q.ID != first.ID || len(h.sink.got) != 1 {
		t.Errorf("asked %s after %s, told %d times", q.ID, first.ID, len(h.sink.got))
	}
}

// An answer that changed nothing is answered with the same question, once.
func TestLandHeadMovedAnsweredWithNothingChanged(t *testing.T) {
	h := oneReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
	h.turn(0)
	for n := 1; n <= 3; n++ {
		for range 5 {
			h.turn(10 * time.Minute)
		}
		q := h.asks("unanswered", "check fails")
		if len(h.sink.got) != n {
			t.Fatalf("told %d times after %d answers", len(h.sink.got), n-1)
		}
		h.clock.at = h.clock.at.Add(time.Minute)
		h.answer(q.ID)
		h.turn(time.Minute)
	}
}

func TestLandHeadMovedGuards(t *testing.T) {
	t.Run("the policy tightened before the merge", func(t *testing.T) {
		for _, policy := range []projectpolicy.LandingPolicy{projectpolicy.LandingSignedAll, projectpolicy.LandingSignedSensitive} {
			h := oneReady(t)
			h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Paths = []string{"internal/creds/a.go"} })
			h.host.before = func(n int) {
				if n == 2 {
					h.host.policy = policy
				}
			}
			h.turn(0)
			h.wants(string(policy), "wi-1", orchestrator.PhaseReview, "", 0)
			if it := h.landings()[0]; it.Outcome != orchestrator.OutcomeCancelled {
				t.Errorf("%s: the landing ended %q", policy, it.Outcome)
			}
		}
	})
	t.Run("the task edited after its run", func(t *testing.T) {
		w, it := readyItem("wi-1", landRunA)
		w.Brief += " And one thing more."
		h := newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
		h.turn(0)
		h.wants("edited", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		h.asks("edited", "edited after its run")
	})
}
