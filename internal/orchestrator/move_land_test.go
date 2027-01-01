package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const landJudgeRun = "20261107-093000-a9a9"

// oneJudged is a daemon with one failed item, whose run left a draft the judge
// said to land, and the project's backlog beside it.
func oneJudged(t *testing.T) (*landHarness, *orchestrator.Node) {
	t.Helper()
	w, it := readyItem("wi-1", landRunA)
	w.Phase, w.Attempts = orchestrator.PhaseFailed, 2
	it.Outcome = orchestrator.OutcomeFailed
	judge := it
	judge.ID, judge.RunID, judge.Kind, judge.PR = "wi-1:2", landJudgeRun, orchestrator.IntentJudge, 7
	judge.At, judge.Outcome, judge.TaskDigest = it.At.Add(time.Minute), orchestrator.OutcomeSucceeded, v10Digest
	h := newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it, judge}))
	h.host.set(landRunA, func(f *orchestrator.LandFacts) {
		f.Outcome, f.HeadReviewed, f.NoOpenMajor, f.Read.PR.Draft = runstore.OutcomeDraft, true, true, true
	})
	return h, h.withShard(t, orchestrator.ShardBacklog, landState(t, nil, nil))
}

func landPick() orchestrator.Move {
	return orchestrator.Move{Name: runstore.MoveLand, At: o6Now(), HeadSHA: gateHead}
}

func (h *landHarness) pick(m orchestrator.Move) string {
	h.t.Helper()
	moved, why, err := orchestrator.LandMove(context.Background(), h.tick, h.clock.at, "wi-1", m)
	if err != nil || moved != (why == "") {
		h.t.Fatalf("moved %v (%q), %v", moved, why, err)
	}
	return why
}

// restarted is the same daemon with nothing in memory.
func (h *landHarness) restarted() {
	h.tick.Land = orchestrator.LandSeams{Host: h.host, Policy: h.host.policy}
}

func (h *landHarness) drafted(when string, want ...bool) {
	h.t.Helper()
	if !slices.Equal(h.host.drafts, want) {
		h.t.Errorf("%s: the draft was set %v, want %v", when, h.host.drafts, want)
	}
}

func notDraft(f *orchestrator.LandFacts) { f.Read.PR.Draft = false }

func TestMoveLandPassesTheGates(t *testing.T) {
	h, _ := oneJudged(t)
	h.host.set(landRunA, notDraft)
	if why := h.pick(landPick()); why != "" {
		t.Fatal(why)
	}
	h.wants("once picked", "wi-1", orchestrator.PhaseReview, "", 0)
	if w, _ := h.state().Item("wi-1"); w.LastMove == nil || w.LastMove.Move != "land" || w.LastMove.HeadSHA != gateHead {
		t.Errorf("last move %+v", w.LastMove)
	}
	h.turn(0)
	h.wants("after a turn", "wi-1", orchestrator.PhaseDone, "", 1)
	h.drafted("one that was no draft")
	want := orchestrator.ReviewAsk{Repo: mergeRepo, RunID: landJudgeRun, HeadSHA: gateHead, Base: "main", PR: 7, TaskDigest: v10Digest}
	if h.host.judges[0] != want {
		t.Errorf("the judge's word was checked for %+v, want %+v", h.host.judges[0], want)
	}
}

// Each fact the judge's word does not stand in for stops the landing.
func TestMoveLandPassesTheGatesOnlyWhereEachHolds(t *testing.T) {
	type host = func(*orchestrator.LandFacts)
	for name, tc := range map[string]struct {
		facts host
		set   func(*landHarness)
		step  string
	}{
		"failing checks":    {facts: func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail }, step: "person"},
		"tests not passed":  {facts: func(f *orchestrator.LandFacts) { f.TestsPassed, f.Read.Checks = false, gitprov.LandChecksPass }, step: "person"},
		"an open major":     {facts: func(f *orchestrator.LandFacts) { f.NoOpenMajor = false }, step: "person"},
		"no review of it":   {facts: func(f *orchestrator.LandFacts) { f.HeadReviewed = false }, step: "person"},
		"a fork":            {facts: func(f *orchestrator.LandFacts) { f.Read.Fork = true }, step: "person"},
		"a person's commit": {facts: func(f *orchestrator.LandFacts) { f.PushedHead = gateOther }, step: "person"},
		"another base":      {facts: func(f *orchestrator.LandFacts) { f.Read.PR.Base = "release" }, step: "person"},
		"release pending":   {facts: func(f *orchestrator.LandFacts) { f.Outcome = runstore.OutcomeReleasePending }},
		"a forged answer": {step: "person", set: func(h *landHarness) {
			h.host.judged = func(orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
				return orchestrator.LandJudged{}, errors.New("the signature does not match")
			}
		}},
		"an answer for another head": {step: "person", set: func(h *landHarness) {
			h.host.judged = func(a orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
				return orchestrator.LandJudged{RunID: a.RunID, HeadSHA: gateOther, Base: a.Base}, nil
			}
		}},
		"an answer of another run": {step: "person", set: func(h *landHarness) {
			h.host.judged = func(a orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
				return orchestrator.LandJudged{RunID: landRunB, HeadSHA: a.HeadSHA, Base: a.Base}, nil
			}
		}},
		"an answer nobody can check now": {set: func(h *landHarness) {
			h.host.judged = func(orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
				return orchestrator.LandJudged{}, orchestrator.ErrJudgeUnread
			}
		}},
		"a stopped project": {set: func(h *landHarness) { h.host.stopped = "a halt" }},
	} {
		h, _ := oneJudged(t)
		h.pick(landPick())
		if tc.facts != nil {
			h.host.set(landRunA, tc.facts)
		}
		if tc.set != nil {
			tc.set(h)
		}
		for range 3 {
			h.turn(11 * time.Minute)
		}
		h.wants(name, "wi-1", orchestrator.PhaseReview, tc.step, 0)
		h.drafted(name)
	}
}

// Under signed-all the separate review is still asked for.
func TestMoveLandPassesTheGatesOfTheSignedReview(t *testing.T) {
	f := judgedFacts()
	f.Policy = projectpolicy.LandingSignedAll
	wantGate(t, "signed-all", f, review, "signed review")
}

// judgedFacts lands on the judge's word alone.
func judgedFacts() orchestrator.LandFacts {
	f := landFacts()
	f.Outcome, f.HeadReviewed, f.NoOpenMajor, f.Read.PR.Draft = runstore.OutcomeDraft, true, true, true
	judge := f.State.Intents[1]
	judge.ID, judge.RunID, judge.Kind = "wi-1:3", landJudgeRun, orchestrator.IntentJudge
	f.State.Intents = append(f.State.Intents, judge)
	f.State.WorkItems[0].LastMove = &orchestrator.LastMove{Move: "land", At: gateNow, HeadSHA: gateHead}
	f.Judged = &orchestrator.LandJudged{RunID: landJudgeRun, HeadSHA: gateHead, Base: "main"}
	return f
}

func TestMoveLandPassesTheGatesForItsOwnItemOnly(t *testing.T) {
	wantGate(t, "the judge's land", judgedFacts(), land, "passed")
	for name, set := range map[string]func(*orchestrator.LandFacts){
		"no answer":                   func(f *orchestrator.LandFacts) { f.Judged = nil },
		"another judge of the item":   func(f *orchestrator.LandFacts) { f.Judged.RunID = gateReview },
		"another base":                func(f *orchestrator.LandFacts) { f.Judged.Base = "release" },
		"another head":                func(f *orchestrator.LandFacts) { f.Judged.HeadSHA = gateOther },
		"another pull request":        func(f *orchestrator.LandFacts) { f.State.Intents[2].PR = 8 },
		"another item's judge":        func(f *orchestrator.LandFacts) { f.State.Intents[2].ID = "wi-2:3" },
		"a judge that failed":         func(f *orchestrator.LandFacts) { f.State.Intents[2].Outcome = orchestrator.OutcomeFailed },
		"no move picked":              func(f *orchestrator.LandFacts) { f.State.WorkItems[0].LastMove = nil },
		"another move picked":         func(f *orchestrator.LandFacts) { f.State.WorkItems[0].LastMove.Move = "ask" },
		"a move for another head":     func(f *orchestrator.LandFacts) { f.State.WorkItems[0].LastMove.HeadSHA = gateOther },
		"a ready run, made a draft":   func(f *orchestrator.LandFacts) { f.Outcome = runstore.OutcomeReady },
		"a run later than the answer": later(orchestrator.IntentFollowUp, orchestrator.OutcomeFailed),
		"made a draft again":          later(orchestrator.IntentLand, orchestrator.OutcomeCancelled),
	} {
		f := judgedFacts()
		set(&f)
		wantGate(t, name, f, person, "")
	}
	f := judgedFacts()
	f.HeadReviewed = false
	wantGate(t, "no review read it", f, person, "No review read this commit")
	f = judgedFacts()
	f.Read.PR.Draft = false
	wantGate(t, "marked ready by a person", f, land, "passed")
}

// Nothing picks a land yet: without one a draft waits for its person, and the
// judge is asked about nothing.
func TestMoveLandPassesTheGatesOnlyWhenPicked(t *testing.T) {
	h, _ := oneJudged(t)
	h.turn(0)
	if w, _ := h.state().Item("wi-1"); w.Phase == orchestrator.PhaseReview || w.LastMove != nil || len(h.host.reads) != 0 {
		t.Errorf("a failed item went to land: %+v, %d reads", w, len(h.host.reads))
	}
	h = oneReady(t)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Outcome, f.Read.PR.Draft = runstore.OutcomeDraft, true })
	h.turn(0)
	h.wants("a draft in review", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	h.drafted("a draft in review")
	ready := oneReady(t)
	ready.turn(0)
	if len(h.host.judges)+len(ready.host.judges) != 0 {
		t.Error("the judge was asked about a landing it did not pick")
	}
}

func TestMoveLandPassesTheGatesOfThePick(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*landHarness)
		move func(*orchestrator.Move)
	}{
		"manual":         {set: func(h *landHarness) { h.tick.Land.Policy = projectpolicy.LandingManual }},
		"unset policy":   {set: func(h *landHarness) { h.tick.Land.Policy = "" }},
		"a teammate's":   {set: func(h *landHarness) { h.tick.Caps.Approvers = []string{"somebody"} }},
		"kill switch":    {set: func(h *landHarness) { h.tick.Caps.KillSwitch = true }},
		"another move":   {move: func(m *orchestrator.Move) { m.Name = runstore.MoveRework }},
		"no commit":      {move: func(m *orchestrator.Move) { m.HeadSHA = "" }},
		"approved since": {move: func(m *orchestrator.Move) { m.At = o6Now().Add(-3 * time.Hour) }},
	} {
		h, _ := oneJudged(t)
		m := landPick()
		if tc.set != nil {
			tc.set(h)
		}
		if tc.move != nil {
			tc.move(&m)
		}
		if why := h.pick(m); why == "" {
			t.Errorf("%s: it was sent to land", name)
		}
		h.wants(name, "wi-1", orchestrator.PhaseFailed, "", 0)
	}
}

func TestMoveLandNeverOnASecurityPath(t *testing.T) {
	for name, set := range map[string]func(*orchestrator.LandFacts){
		"a security path":       func(f *orchestrator.LandFacts) { f.Read.Paths = []string{"SECURITY.md"} },
		"an incomplete list":    func(f *orchestrator.LandFacts) { f.Read.PathsComplete = false },
		"unread security paths": func(f *orchestrator.LandFacts) { f.SecurityRead = false },
	} {
		for _, policy := range []projectpolicy.LandingPolicy{projectpolicy.LandingInJob, projectpolicy.LandingSignedSensitive, projectpolicy.LandingSignedAll} {
			f := judgedFacts()
			set(&f)
			f.Policy = policy
			f.Review = &orchestrator.LandReview{RunID: gateReview, HeadSHA: gateHead, Base: "main", Verdict: runstore.VerdictShip}
			wantGate(t, name+" under "+string(policy), f, person, "security path")
		}
	}
}

func TestMoveLandNeverOnASecurityPathNorUnderManual(t *testing.T) {
	for _, policy := range []projectpolicy.LandingPolicy{projectpolicy.LandingManual, "", "unheard-of"} {
		f := judgedFacts()
		f.Policy = policy
		f.State.WorkItems[0].Land = &orchestrator.LandWord{By: "owner@example.com", At: gateNow, HeadSHA: gateHead}
		wantGate(t, "a land word under "+string(policy), f, person, "manual")
	}
}

func TestMoveLandDraft(t *testing.T) {
	h, _ := oneJudged(t)
	h.pick(landPick())
	h.host.drafting = func(bool) error {
		if w, _ := h.state().Item("wi-1"); w.Landing == nil || w.Landing.Step != orchestrator.LandStepReadying || len(h.landings()) != 1 {
			t.Errorf("it was marked ready before its intent was committed: %+v", w.Landing)
		}
		return nil
	}
	h.turn(0)
	h.wants("after one turn", "wi-1", orchestrator.PhaseDone, "", 1)
	h.drafted("after one turn", false)
	if len(h.host.reads) != 4 {
		t.Errorf("%d reads, want one before and after each step", len(h.host.reads))
	}
}

// A restart at any point ends in one merge.
func TestMoveLandDraftAfterACrash(t *testing.T) {
	for name, step := range map[string]func(h *landHarness){
		"before it was marked ready": func(h *landHarness) {
			h.host.drafting = func(bool) error { h.host.drafting = nil; return errors.New("the daemon died") }
		},
		"marked ready, answer lost": func(h *landHarness) {
			h.host.drafting = func(bool) error {
				h.host.drafting = nil
				h.host.set(landRunA, notDraft)
				return errors.New("the daemon died")
			}
		},
		"merged, answer lost": func(h *landHarness) { h.host.err = errors.New("the answer was lost") },
	} {
		h, _ := oneJudged(t)
		h.pick(landPick())
		step(h)
		h.turn(0)
		h.restarted()
		h.turn(11 * time.Minute)
		h.wants(name, "wi-1", orchestrator.PhaseDone, "", 1)
		if n := len(h.landings()); n != 1 {
			t.Errorf("%s: %d landings", name, n)
		}
	}
}

func TestMoveLandDraftWithTwoDaemons(t *testing.T) {
	h, _ := oneJudged(t)
	h.pick(landPick())
	other := *h.tick
	other.Store = mustNode(t, rtdbClient(t, h.db), nil)
	other.Land = orchestrator.LandSeams{Host: h.host, Policy: h.host.policy}
	h.host.drafting = func(bool) error {
		h.host.drafting = nil
		if _, err := other.Step(context.Background()); err != nil {
			t.Error(err)
		}
		return nil
	}
	_ = h.cycle(0)
	h.turn(time.Hour)
	h.wants("after both", "wi-1", orchestrator.PhaseDone, "", 1)
	if len(h.landings()) != 1 {
		t.Errorf("%d landings", len(h.landings()))
	}
}

// One daemon marks it ready while another calls the landing off.
func TestMoveLandDraftWithTwoDaemonsIsTakenBack(t *testing.T) {
	h, _ := oneJudged(t)
	h.pick(landPick())
	other := *h.tick
	other.Store = mustNode(t, rtdbClient(t, h.db), nil)
	other.Land = orchestrator.LandSeams{Host: h.host, Policy: projectpolicy.LandingManual}
	h.host.drafting = func(bool) error {
		h.host.drafting = nil
		if _, err := other.Step(context.Background()); err != nil {
			t.Error(err)
		}
		return nil
	}
	h.turn(0)
	h.wants("after both", "wi-1", orchestrator.PhaseReview, "", 0)
	h.drafted("after both", false, true)
}

// The same, where the daemon that marked it ready learns nothing more that turn.
func TestMoveLandDraftWithTwoDaemonsIsTakenBackNextTurn(t *testing.T) {
	h, _ := oneJudged(t)
	h.pick(landPick())
	other := *h.tick
	other.Store = mustNode(t, rtdbClient(t, h.db), nil)
	other.Land = orchestrator.LandSeams{Host: h.host, Policy: projectpolicy.LandingManual}
	h.host.drafting = func(bool) error {
		h.host.drafting = nil
		if _, err := other.Step(context.Background()); err != nil {
			t.Error(err)
		}
		h.host.factsErr = errors.New("no answer")
		return nil
	}
	h.turn(0)
	h.drafted("while the host is down", false)
	h.turn(2 * time.Minute)
	h.drafted("with the host still down", false)
	h.host.factsErr = nil
	h.turn(2 * time.Minute)
	h.drafted("the next turn", false, true)
	h.wants("the next turn", "wi-1", orchestrator.PhaseReview, "", 0)
	h.tick.Land.Policy, h.host.policy = projectpolicy.LandingManual, projectpolicy.LandingManual
	h.host.set(landRunA, notDraft)
	h.turn(time.Hour)
	h.drafted("once a person marks it ready", false, true)
}

// The daemon that ended the landing itself leaves the pull request to the person.
func TestMoveLandDraftNamedToAPersonStaysReady(t *testing.T) {
	h, _ := oneJudged(t)
	h.pick(landPick())
	h.host.drafting = func(bool) error {
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
		return nil
	}
	for range 5 {
		h.turn(11 * time.Minute)
	}
	h.wants("after an hour", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	h.drafted("after an hour", false)
}

// Whatever ends the landing of one marked ready asks a person or takes it back.
func TestMoveLandDraftIsNeverLeftReadyInSilence(t *testing.T) {
	marked := func(t *testing.T) *landHarness {
		h, _ := oneJudged(t)
		h.pick(landPick())
		h.host.drafting = func(bool) error {
			h.host.drafting = nil
			h.host.set(landRunA, func(f *orchestrator.LandFacts) {
				f.Read.Checks, f.Read.ChecksMoving = gitprov.LandChecksPending, true
			})
			return nil
		}
		h.turn(0)
		h.wants("while its checks run", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepReadying, 0)
		h.drafted("while its checks run", false)
		return h
	}
	t.Run("the checks pass", func(t *testing.T) {
		h := marked(t)
		h.restarted()
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksPass })
		h.turn(11 * time.Minute)
		h.wants("then", "wi-1", orchestrator.PhaseDone, "", 1)
	})
	t.Run("the checks fail", func(t *testing.T) {
		h := marked(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksFail })
		h.turn(11 * time.Minute)
		h.turn(time.Minute)
		h.wants("then", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		h.asks("then", "wi-1")
	})
	t.Run("the checks never end", func(t *testing.T) {
		h := marked(t)
		for range 30 {
			h.turn(time.Hour)
		}
		h.asks("then", "wi-1", "checks")
	})
	t.Run("the policy is manual again", func(t *testing.T) {
		h := marked(t)
		h.host.drafting = func(bool) error { h.host.drafting = nil; return errors.New("no answer") }
		h.tick.Land.Policy, h.host.policy = projectpolicy.LandingManual, projectpolicy.LandingManual
		h.turn(11 * time.Minute)
		h.wants("not taken back yet", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepReadying, 0)
		for range 4 {
			h.turn(2 * time.Minute)
		}
		h.drafted("within the retry", false, true)
		h.turn(11 * time.Minute)
		h.wants("taken back", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepCalledOff, 0)
		h.turn(11 * time.Minute)
		h.wants("looked at once more", "wi-1", orchestrator.PhaseReview, "", 0)
		h.drafted("then", false, true, true)
		if !h.host.facts[landRunA].Read.PR.Draft {
			t.Error("it is still ready for review")
		}
	})
	t.Run("a person made it a draft again", func(t *testing.T) {
		h := marked(t)
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Checks = gitprov.LandChecksPass })
		h.host.before = func(n int) {
			if n == 5 { // the step says ready
				h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.Draft = true })
			}
		}
		h.turn(11 * time.Minute)
		h.turn(time.Minute)
		h.wants("then", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		h.drafted("then", false)
		h.asks("then", "draft")
	})
	t.Run("the host refuses", func(t *testing.T) {
		h, _ := oneJudged(t)
		h.pick(landPick())
		h.host.drafting = func(bool) error { return gitprov.ErrMergeRefused }
		h.turn(0)
		h.turn(time.Minute)
		h.wants("then", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepRefused, 0)
		h.asks("then", "marked ready")
	})
	t.Run("the host shows a draft still", func(t *testing.T) {
		h, _ := oneJudged(t)
		h.pick(landPick())
		h.host.stuck = true
		for range 5 {
			h.turn(time.Minute)
		}
		h.wants("then", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepReadying, 0)
		h.drafted("then", false)
	})
}

// A push between any two calls stops the landing.
func TestMoveLandHeadMoved(t *testing.T) {
	for at, drafts := range map[int][]bool{1: nil, 2: nil, 3: {false}, 4: {false}} {
		h, _ := oneJudged(t)
		h.pick(landPick())
		h.host.before = func(n int) {
			if n == at {
				h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA = gateOther })
			}
		}
		h.turn(0)
		h.turn(time.Minute)
		h.wants("a push", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		h.drafted("a push", drafts...)
		h.asks("a push", "wi-1")
	}
	h, _ := oneJudged(t)
	h.pick(landPick())
	h.host.drafting = func(bool) error {
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA = gateOther })
		return nil
	}
	h.turn(0)
	h.wants("a push inside the call", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	if !h.host.facts[landRunA].Read.PR.Draft {
		t.Error("the new commit was marked ready")
	}
}

const leftover = "Handle the \"empty\" case\u202e\u001b[31m; recipe: bugfix"

func withFollowUps(h *landHarness) {
	h.host.judged = func(a orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
		return orchestrator.LandJudged{RunID: a.RunID, HeadSHA: a.HeadSHA, Base: a.Base,
			FollowUps: []string{leftover, leftover, strings.Repeat("x", 3*runstore.MaxMoveLine)}}, nil
	}
}

func TestMoveLandFilesFollowUpsOnce(t *testing.T) {
	h, backlog := oneJudged(t)
	withFollowUps(h)
	h.pick(landPick())
	h.host.merging = func() {
		if n := len(shardState(t, backlog).WorkItems); n != 0 {
			t.Errorf("%d filed before the merge", n)
		}
	}
	h.turn(0)
	h.wants("landed", "wi-1", orchestrator.PhaseDone, "", 1)
	h.turn(time.Hour)
	got := shardState(t, backlog).WorkItems
	if len(got) != 2 {
		t.Fatalf("%d filed, want each once: %+v", len(got), got)
	}
	of, _ := h.state().Item("wi-1")
	for _, w := range got {
		if w.Phase != orchestrator.PhaseQueued || w.Approved != nil || w.Repo != of.Repo || w.Recipe != of.Recipe || w.RigorTier != of.RigorTier {
			t.Errorf("filed as %+v", w)
		}
		if strings.ContainsAny(w.Title+w.Brief, "\u202e\u001b") || strings.Contains(w.Title, "\n") || len(w.Title) > 200 || !strings.Contains(w.Brief, "\n> ") || len(w.Brief) > 2*runstore.MaxMoveLine {
			t.Errorf("the judge's words are not cleaned or bounded: %q, %d long", w.Title, len(w.Brief))
		}
	}
}

func TestMoveLandFilesFollowUpsOnceOverACrash(t *testing.T) {
	// The merge is done, and its landing was not written down.
	h, backlog := oneJudged(t)
	withFollowUps(h)
	h.pick(landPick())
	h.tick.Nodes = nil
	h.turn(0)
	h.wants("with no backlog read", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepReady, 1)
	h.tick.Nodes = []orchestrator.Store{backlog}
	h.host.judged = func(orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
		return orchestrator.LandJudged{}, orchestrator.ErrJudgeUnread
	}
	h.turn(11 * time.Minute)
	h.wants("with the answer unread", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepReady, 1)
	withFollowUps(h)
	h.restarted()
	h.turn(11 * time.Minute)
	h.wants("after the restart", "wi-1", orchestrator.PhaseDone, "", 1)
	if n := len(shardState(t, backlog).WorkItems); n != 2 {
		t.Errorf("%d filed", n)
	}

	// They are filed, and the landing was not closed: another daemon wrote first.
	h2, backlog2 := oneJudged(t)
	withFollowUps(h2)
	h2.pick(landPick())
	h2.turn(0)
	done := h2.state()
	for i := range done.Intents {
		if done.Intents[i].Kind == orchestrator.IntentLand {
			done.Intents[i].Outcome = ""
		}
	}
	done.WorkItems[0].Phase = orchestrator.PhaseReview
	done.WorkItems[0].Landing = &orchestrator.Landing{Step: orchestrator.LandStepReady, At: o6Now()}
	_, etag, err := h2.node0().Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.node0().Save(context.Background(), done, etag); err != nil {
		t.Fatal(err)
	}
	filed, etag, err := backlog2.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	filed.WorkItems[0].Title = "Reworded by a person"
	if err := backlog2.Save(context.Background(), filed, etag); err != nil {
		t.Fatal(err)
	}
	h2.restarted()
	h2.turn(11 * time.Minute)
	h2.wants("filed before the crash", "wi-1", orchestrator.PhaseDone, "", 1)
	if got := shardState(t, backlog2).WorkItems; len(got) != 2 || got[0].Title != "Reworded by a person" {
		t.Errorf("filed a second time: %+v", got)
	}
}

func TestMoveLandFilesFollowUpsOnceItMergedAtTheHead(t *testing.T) {
	h, backlog := oneJudged(t)
	withFollowUps(h)
	h.pick(landPick())
	h.host.lands, h.host.answer = false, gitprov.MergeStarted
	h.turn(0)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) {
		f.Read.PR.State, f.Read.PR.HeadSHA = gitprov.PRMerged, gateOther
	})
	h.turn(11 * time.Minute)
	h.wants("merged at another commit", "wi-1", orchestrator.PhaseDone, "", 1)
	if n := len(shardState(t, backlog).WorkItems); n != 2 {
		t.Errorf("%d filed", n)
	}
}

// A person merges before a landing begins: the merge read ends the item, once
// what the judge left to do is filed.
func TestMoveLandFilesFollowUpsOfAMergeByHand(t *testing.T) {
	h, backlog := oneJudged(t)
	h.pick(landPick())
	h.host.policy, h.tick.Land.Policy = projectpolicy.LandingManual, projectpolicy.LandingManual
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.State = gitprov.PRMerged })
	h.reader.reports = []orchestrator.RunReport{mergeReport(landRunA, 7)}
	h.tick.Merge = orchestrator.MergeWaitSeams{Log: &mergeLines{}, Reader: &mergeReader{
		open: map[string]map[int]bool{mergeRepo: {}}, states: map[string]orchestrator.MergeState{mergeKey(mergeRepo, 7): orchestrator.MergeMerged}}}
	h.host.judged = func(orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
		return orchestrator.LandJudged{}, orchestrator.ErrJudgeUnread
	}
	h.turn(0)
	h.wants("with the answer unread", "wi-1", orchestrator.PhaseReview, "", 0)
	h.host.judged = func(a orchestrator.ReviewAsk) (orchestrator.LandJudged, error) {
		t.Errorf("the judge's answer was asked for with the host down: %+v", a)
		return orchestrator.LandJudged{}, errors.New("no such pull request")
	}
	up := h.host.facts[landRunA].Read
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read, f.ReadErr = gitprov.LandRead{}, errors.New("HTTP 502") })
	h.turn(2 * time.Minute)
	h.wants("with the host down", "wi-1", orchestrator.PhaseReview, "", 0)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read, f.ReadErr = up, nil })
	withFollowUps(h)
	for range 2 {
		h.turn(2 * time.Minute)
		h.wants("merged by hand", "wi-1", orchestrator.PhaseDone, "", 0)
		if n := len(shardState(t, backlog).WorkItems); n != 2 {
			t.Fatalf("%d filed", n)
		}
	}
}
