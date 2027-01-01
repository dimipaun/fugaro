package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// reviewing is a daemon whose reviews go to jobs.
type reviewing struct {
	*landHarness
	jobs *preparing
}

// needsReview is a daemon with one ready pull request that lands on a signed
// review only, and an approval with runs left.
func needsReview(t *testing.T, left int) *reviewing {
	t.Helper()
	w, it := readyItem("wi-1", landRunA)
	w.RunsLeft = &left
	h := newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
	h.tick.Land.Policy, h.host.policy = projectpolicy.LandingSignedAll, projectpolicy.LandingSignedAll
	return &reviewing{h, h.withJobs()}
}

func (h *landHarness) withJobs() *preparing {
	jobs := &preparing{}
	h.tick.Launcher = jobs
	return jobs
}

func (h *reviewing) reviews() []orchestrator.Intent {
	h.t.Helper()
	return slices.DeleteFunc(h.state().Intents, func(it orchestrator.Intent) bool { return it.Kind != orchestrator.IntentReview })
}

// started holds the daemon to n review intents, each with one start of its own.
func (h *reviewing) started(when string, n int) []orchestrator.Intent {
	h.t.Helper()
	got := h.reviews()
	if len(got) != n {
		h.t.Fatalf("%s: %d reviews, want %d: %+v", when, len(got), n, got)
	}
	for _, it := range got {
		starts := 0
		for _, s := range h.jobs.steps {
			if s == "start "+it.RunID {
				starts++
			}
		}
		if starts != 1 {
			h.t.Errorf("%s: the review %s was started %d times: %v", when, it.ID, starts, h.jobs.steps)
		}
	}
	return got
}

// ends reports the newest review's run as ended.
func (h *reviewing) ends(outcome orchestrator.Outcome, why string) {
	h.t.Helper()
	all := h.reviews()
	h.reader.reports = append(slices.DeleteFunc(h.reader.reports, func(r orchestrator.RunReport) bool { return !r.Finished }), orchestrator.RunReport{RunID: all[len(all)-1].RunID, Started: true, Finished: true,
		Outcome: outcome, PRNumber: 7, Halt: orchestrator.Halt{Reason: why}})
}

func TestLandReviewLaunchedOnce(t *testing.T) {
	h := needsReview(t, 4)
	h.turn(0)
	it := h.started("after one cycle", 1)[0]
	if want := []string{"prepare " + it.RunID, "start " + it.RunID}; !slices.Equal(h.jobs.steps, want) {
		t.Errorf("the launch went %v, want %v", h.jobs.steps, want)
	}
	if spec := h.jobs.specs[0]; spec.Kind != orchestrator.IntentReview || spec.PR != 7 || spec.Recipe != orchestrator.RecipeReview || spec.Repo != mergeRepo || spec.Reviews != landRunA {
		t.Errorf("the review was launched as %+v", spec)
	}
	if it.ID != "wi-1:2" || it.PR != 7 || it.TaskDigest != v10Digest || it.Outcome != "" {
		t.Errorf("the intent is %+v", it)
	}
	h.reader.reports = []orchestrator.RunReport{{RunID: it.RunID, Started: true}}
	for range 5 {
		h.turn(5 * time.Minute)
	}
	h.started("while it runs", 1)
	h.wants("while it runs", "wi-1", orchestrator.PhaseReview, "", 0)
	if len(h.host.asked) != 0 {
		t.Error("an unfinished review was verified")
	}
	h.ends(orchestrator.OutcomeSucceeded, "")
	h.turn(5 * time.Minute)
	h.started("once it shipped", 1)
	h.wants("once it shipped", "wi-1", orchestrator.PhaseDone, "", 1)
	want := orchestrator.ReviewAsk{Repo: mergeRepo, RunID: it.RunID, HeadSHA: gateHead, Base: "main", PR: 7, TaskDigest: v10Digest}
	for _, ask := range h.host.asked {
		if ask != want {
			t.Errorf("verified %+v, want %+v", ask, want)
		}
	}
	if len(h.questions()) != 0 {
		t.Errorf("a person was asked: %+v", h.questions())
	}
}

// Only a pull request the policy sends to a signed review gets one.
func TestLandReviewLaunchedOnceWhereThePolicyAsks(t *testing.T) {
	for name, tc := range map[string]struct {
		policy projectpolicy.LandingPolicy
		path   string
		want   int
	}{
		"in-job":                             {projectpolicy.LandingInJob, "internal/creds/a.go", 0},
		"signed-sensitive, an ordinary path": {projectpolicy.LandingSignedSensitive, "src/a.go", 0},
		"signed-sensitive, a security path":  {projectpolicy.LandingSignedSensitive, "internal/creds/a.go", 1},
		"signed-sensitive, a person's path":  {projectpolicy.LandingSignedSensitive, "SECURITY.md", 0},
		"signed-all, a person's path":        {projectpolicy.LandingSignedAll, "a/CLAUDE.md", 0},
	} {
		h := needsReview(t, 4)
		h.tick.Land.Policy, h.host.policy = tc.policy, tc.policy
		h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Paths = []string{tc.path} })
		h.turn(0)
		h.started(name, tc.want)
	}
}

// No review is paid for where a person reads the change anyway: they are asked
// once, with the path, and their word lands it.
func TestLandReviewNoneWhereAPersonReads(t *testing.T) {
	h := needsReview(t, 4)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.Paths = []string{"src/a.go", "a/CLAUDE.md"} })
	h.turn(0)
	h.asks("at first", "wi-1", "a/CLAUDE.md", "`fugaro orchestrator land wi-1`")
	for range 20 {
		h.turn(11 * time.Minute)
	}
	h.started("hours later", 0)
	h.asks("hours later", "a/CLAUDE.md")
	h.wants("hours later", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	if len(h.sink.got) != 1 {
		t.Errorf("told %d times", len(h.sink.got))
	}
	h.clock.at = h.clock.at.Add(time.Minute)
	h.writes(orchestrator.Person, orchestrator.Op{Op: orchestrator.OpWorkItemLand, Land: &orchestrator.LandOp{ID: "wi-1", HeadSHA: gateHead}})
	h.turn(0)
	h.started("after the word", 0)
	h.wants("after the word", "wi-1", orchestrator.PhaseDone, "", 1)
}

func TestLandReviewNoneForACriticalTask(t *testing.T) {
	h := needsReview(t, 4)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Rigor = rigor.Critical })
	for range 20 {
		h.turn(11 * time.Minute)
	}
	h.started("hours later", 0)
	h.asks("hours later", "Its rigor is critical", "`fugaro orchestrator land wi-1`")
	h.wants("hours later", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	if len(h.sink.got) != 1 {
		t.Errorf("told %d times", len(h.sink.got))
	}
}

func TestLandReviewLaunchedOnceNotUnderManual(t *testing.T) {
	for name, set := range map[string]func(*reviewing, *orchestrator.State){
		"manual":          func(h *reviewing, _ *orchestrator.State) { h.tick.Land.Policy, h.host.policy = "", "" },
		"state version 9": func(_ *reviewing, s *orchestrator.State) { s.SchemaVersion = orchestrator.HeldSchemaVersion },
	} {
		w, it := readyItem("wi-1", landRunA)
		s := landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it})
		h := &reviewing{}
		if name == "state version 9" {
			s.Intents[0].Kind, s.Intents[0].Base = "", ""
			set(h, &s)
		}
		h.landHarness = newLand(t, s)
		h.jobs = h.withJobs()
		h.tick.Land.Policy, h.host.policy = projectpolicy.LandingSignedAll, projectpolicy.LandingSignedAll
		if name == "manual" {
			set(h, nil)
		}
		rev := h.rev()
		for range 10 {
			h.turn(30 * time.Minute)
		}
		if h.rev() != rev || len(h.jobs.steps)+len(h.host.reads)+h.host.standing+len(h.host.asked) != 0 || len(h.questions()) != 0 || len(h.sink.got) != 0 {
			t.Errorf("%s: revision %d of %d, launched %v, read %v, asked %+v", name, h.rev(), rev, h.jobs.steps, h.host.reads, h.questions())
		}
	}
}

func TestLandReviewLaunchedOnceAfterACrash(t *testing.T) {
	t.Run("before the intent", func(t *testing.T) {
		h := needsReview(t, 4)
		h.jobs.refuse = errors.New("the bucket gives no answer")
		h.turn(0)
		h.started("with no task stored", 0)
		h.restart()
		h.tick.Launcher, h.jobs.refuse = h.jobs, nil
		h.turn(time.Minute)
		h.started("after the restart", 1)
	})
	t.Run("before the start", func(t *testing.T) {
		h := needsReview(t, 4)
		h.jobs.started = errors.New("the daemon died here")
		_ = h.cycle(0)
		it := h.reviews()[0]
		h.restart()
		h.jobs = h.withJobs()
		for range 3 {
			h.turn(11 * time.Minute)
			h.reader.reports = []orchestrator.RunReport{{RunID: it.RunID, Started: true}}
		}
		if got := h.started("after the restart", 1); got[0].RunID != it.RunID {
			t.Errorf("recovery started %s, want %s", got[0].RunID, it.RunID)
		}
	})
	t.Run("after the start", func(t *testing.T) {
		h := needsReview(t, 4)
		h.turn(0)
		h.ends(orchestrator.OutcomeSucceeded, "")
		h.restart()
		h.tick.Launcher = h.jobs
		h.turn(time.Minute)
		h.started("after the restart", 1)
		h.wants("after the restart", "wi-1", orchestrator.PhaseDone, "", 1)
	})
}

func TestLandReviewLaunchedOnceWithTwoDaemons(t *testing.T) {
	h := needsReview(t, 4)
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
	h.turn(time.Minute)
	h.started("after both", 1)
}

func TestLandReviewLaunchedOnceInAPlanNode(t *testing.T) {
	h := &reviewing{landHarness: newLand(t, landState(t, nil, nil))}
	h.jobs = h.withJobs()
	h.tick.Land.Policy, h.host.policy = projectpolicy.LandingSignedAll, projectpolicy.LandingSignedAll
	w, it := readyItem("wi-1", landRunA)
	plan := h.withShard(t, orchestrator.PlanShard("a-plan"), landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
	h.turn(0)
	if s := shardState(t, plan); len(s.Intents) != 2 || s.Intents[1].Kind != orchestrator.IntentReview || len(h.jobs.steps) != 2 {
		t.Errorf("the plan's node has %+v after %v", s.Intents, h.jobs.steps)
	}
}

// A review takes a slot, and one that waits for it is a person's in the end.
func TestLandReviewLaunchedOnceUnderTheRunCap(t *testing.T) {
	h := needsReview(t, 4)
	h.tick.Caps.MaxRunning = 1
	w, it := o6OpenItem("wi-2", sweepRun, o6Now(), o6Now())
	s := h.state()
	s.WorkItems, s.Intents = append(s.WorkItems, w), append(s.Intents, it)
	_, etag, err := h.node0().Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.node0().Save(context.Background(), s, etag); err != nil {
		t.Fatal(err)
	}
	h.reader.reports = []orchestrator.RunReport{{RunID: sweepRun, Started: true}}
	h.turn(0)
	h.started("with no slot", 0)
	if got := h.waiting("wi-1"); got.HeldBy == "" {
		t.Errorf("waiting %+v", got)
	}
	h.reader.reports[0] = mergeReport(sweepRun, 9)
	h.turn(time.Minute)
	h.started("with a slot", 1)
}

// A review that says nothing of the commit is made again, once.
func TestLandReviewLaunchedOnceMoreAfterNoAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		outcome orchestrator.Outcome
		review  error
	}{
		"the run failed":            {outcome: orchestrator.OutcomeFailed},
		"it is of another commit":   {orchestrator.OutcomeSucceeded, fmt.Errorf("%w: made for an older one", orchestrator.ErrReviewMoved)},
		"the run failed, and twice": {outcome: orchestrator.OutcomeFailed},
	} {
		h := needsReview(t, 5)
		h.turn(0)
		h.host.review = func(orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
			return orchestrator.LandReview{}, tc.review
		}
		h.ends(tc.outcome, "the disk is full")
		h.turn(5 * time.Minute)
		h.started(name, 2)
		if name == "the run failed, and twice" {
			h.ends(tc.outcome, "the disk is full")
			for range 10 {
				h.turn(11 * time.Minute)
			}
			h.started(name, 2)
			q := h.asks(name, h.reviews()[1].RunID, "the disk is full")
			h.clock.at = h.clock.at.Add(time.Minute)
			h.answer(q.ID)
			h.turn(time.Minute)
			h.started(name+", answered", 3)
			continue
		}
		h.host.review = nil
		h.ends(orchestrator.OutcomeSucceeded, "")
		h.turn(5 * time.Minute)
		h.wants(name, "wi-1", orchestrator.PhaseDone, "", 1)
	}
}

// What another review would not settle is a person's at once, and asked once.
func TestLandReviewLaunchedOnceThenAPerson(t *testing.T) {
	for name, tc := range map[string]struct {
		outcome orchestrator.Outcome
		halt    string
		review  func(orchestrator.ReviewAsk) (orchestrator.LandReview, error)
		says    string
	}{
		"it asks for changes": {orchestrator.OutcomeSucceeded, "", func(a orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
			return orchestrator.LandReview{RunID: a.RunID, HeadSHA: a.HeadSHA, Base: a.Base, Verdict: "needs-fixes"}, nil
		}, "asks for changes"},
		"it ships with a major issue": {orchestrator.OutcomeSucceeded, "", func(a orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
			return orchestrator.LandReview{RunID: a.RunID, HeadSHA: a.HeadSHA, Base: a.Base, Verdict: runstore.VerdictShip}, nil
		}, "lists a blocker or major issue"},
		"its signature is not ours": {orchestrator.OutcomeSucceeded, "", func(orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
			return orchestrator.LandReview{}, errors.New("the signature does not verify")
		}, "the signature does not verify"},
		"its run was halted": {orchestrator.OutcomeRefused, "its budget is spent", nil, "its budget is spent"},
		"it names another run": {orchestrator.OutcomeSucceeded, "", func(a orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
			return orchestrator.LandReview{RunID: landRunB, HeadSHA: a.HeadSHA, Base: a.Base, Verdict: runstore.VerdictShip, Clean: true}, nil
		}, "says nothing of this commit"},
	} {
		h := needsReview(t, 5)
		h.turn(0)
		h.host.review = tc.review
		h.ends(tc.outcome, tc.halt)
		for range 20 {
			h.turn(11 * time.Minute)
		}
		h.started(name, 1)
		h.wants(name, "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		h.asks(name, tc.says)
	}
}

// A review nobody can check now lands nothing, and is checked again.
func TestLandReviewLaunchedOnceWhileUnread(t *testing.T) {
	h := needsReview(t, 5)
	h.turn(0)
	h.host.review = func(orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
		return orchestrator.LandReview{}, fmt.Errorf("%w: the service gives no answer", orchestrator.ErrReviewUnread)
	}
	h.ends(orchestrator.OutcomeSucceeded, "")
	// A policy that stops asking for reviews does not land past one that may refuse.
	h.turn(time.Minute)
	h.host.policy = projectpolicy.LandingInJob
	for range 8 {
		h.turn(6 * time.Minute)
	}
	h.started("while unread", 1)
	h.wants("while unread", "wi-1", orchestrator.PhaseReview, "", 0)
	h.asks("while unread", "no answer")
	h.host.review = nil
	h.turn(time.Minute)
	h.wants("once read", "wi-1", orchestrator.PhaseDone, "", 1)
}

// A later run's commit gets a review of its own, whatever the older one said.
func TestLandReviewLaunchedOnceForANewHead(t *testing.T) {
	w, it := readyItem("wi-1", landRunA)
	old := it
	old.ID, old.RunID, old.Kind, old.PR, old.TaskDigest = "wi-1:2", "20261107-090002-e3e3", orchestrator.IntentReview, 7, v10Digest
	next := it
	next.ID, next.RunID, next.Kind, next.PR = "wi-1:3", landRunB, orchestrator.IntentFollowUp, 7
	left := 2
	w.Attempts, w.RunID, w.RunsLeft = 3, landRunB, &left
	h := &reviewing{landHarness: newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it, old, next}))}
	h.jobs = h.withJobs()
	h.tick.Land.Policy, h.host.policy = projectpolicy.LandingSignedAll, projectpolicy.LandingSignedAll
	h.host.facts[landRunB] = landPR(landRunA, 7)
	h.turn(0)
	if got := h.reviews(); len(got) != 2 || got[1].ID != "wi-1:4" || len(h.host.asked) != 0 {
		t.Errorf("reviews %+v, verified %+v", got, h.host.asked)
	}
}

// A commit after the review voids it: nothing lands, and no review loops.
func TestLandReviewLaunchedOnceThenAPush(t *testing.T) {
	h := needsReview(t, 5)
	h.turn(0)
	h.host.set(landRunA, func(f *orchestrator.LandFacts) { f.Read.PR.HeadSHA, f.ReadErr = gateOther, gitprov.ErrHeadMoved })
	h.ends(orchestrator.OutcomeSucceeded, "")
	for range 10 {
		h.turn(11 * time.Minute)
	}
	h.started("after a push", 1)
	h.wants("after a push", "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
	h.asks("after a push", "review the new commits")
}

func TestLandReviewLaunchedOnceNotForAnEditedTask(t *testing.T) {
	w, it := readyItem("wi-1", landRunA)
	w.Brief += " and more"
	h := &reviewing{landHarness: newLand(t, landState(t, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))}
	h.jobs = h.withJobs()
	h.tick.Land.Policy, h.host.policy = projectpolicy.LandingSignedAll, projectpolicy.LandingSignedAll
	h.turn(0)
	h.started("an edited task", 0)
	h.asks("an edited task", "edited")
}

// A start refused for good is not tried for ever (issue 7730).
func TestLandReviewLaunchedOnceRefusedForGood(t *testing.T) {
	h := needsReview(t, 5)
	h.jobs.refuse = fmt.Errorf("%w: the project has no review job", orchestrator.ErrFollowUpRefused)
	for range 8 {
		h.turn(11 * time.Minute)
	}
	h.started("refused before its intent", 0)
	h.asks("refused before its intent", "the project has no review job")

	h = needsReview(t, 5)
	h.jobs.started = fmt.Errorf("%w: the image is gone", orchestrator.ErrFollowUpRefused)
	for range 20 {
		h.turn(11 * time.Minute)
	}
	if got := h.reviews(); len(got) != 2 || got[0].Outcome != orchestrator.OutcomeAbandoned || got[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("reviews %+v", got)
	}
	h.asks("refused after its intent", "the image is gone")
}

func TestLandReviewCountsAgainstTheLimit(t *testing.T) {
	h := needsReview(t, 1)
	h.turn(0)
	h.started("with one run left", 1)
	if w, _ := h.state().Item("wi-1"); left(w) != "0" {
		t.Errorf("%s runs left after the review", left(w))
	}
	// The review's own answer still lands it: the limit stops runs only.
	h.ends(orchestrator.OutcomeSucceeded, "")
	h.turn(5 * time.Minute)
	h.wants("at the limit", "wi-1", orchestrator.PhaseDone, "", 1)
}

func TestLandReviewCountsAgainstTheLimitOnce(t *testing.T) {
	for name, runs := range map[string]int{"none left": 0, "its last one failed": 1} {
		h := needsReview(t, runs)
		if runs == 0 {
			s, etag, err := h.node0().Load(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			w := &s.WorkItems[0]
			at := w.Approved.At
			w.SpentApprovalAt, w.SpentApprovalBy, w.Approved = &at, w.Approved.By, nil
			if err := h.node0().Save(context.Background(), s, etag); err != nil {
				t.Fatal(err)
			}
		}
		h.turn(0)
		if runs > 0 {
			h.ends(orchestrator.OutcomeFailed, "the disk is full")
		}
		for range 20 {
			h.turn(11 * time.Minute)
		}
		h.started(name, runs)
		h.wants(name, "wi-1", orchestrator.PhaseReview, orchestrator.LandStepPerson, 0)
		q := h.asks(name, "approve")
		told := 0
		for _, n := range h.sink.got {
			if n.Subject == q.ID {
				told++
			}
		}
		if told != 1 {
			t.Errorf("%s: told %d times", name, told)
		}
		s, etag, err := h.node0().Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		s, err = orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0]))}},
			orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: h.clock.at, RunsPerTask: 3})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.node0().Save(context.Background(), s, etag); err != nil {
			t.Fatal(err)
		}
		h.turn(11 * time.Minute)
		h.started(name+", approved again", runs+1)
	}
}

func TestLandReviewLaunchedOnceReasonsAreShort(t *testing.T) {
	h := needsReview(t, 5)
	h.turn(0)
	h.ends(orchestrator.OutcomeRefused, strings.Repeat("a long story ", 40))
	h.turn(5 * time.Minute)
	h.turn(31 * time.Minute)
	if q := h.asks("a long reason", "a long story"); len([]rune(q.Question)) > 400 {
		t.Errorf("the question is %d characters: %s", len([]rune(q.Question)), q.Question)
	}
}

func TestLandReviewLaunchedOnceAndNeverEnding(t *testing.T) {
	h := needsReview(t, 5)
	h.turn(0)
	it := h.reviews()[0]
	h.reader.reports = []orchestrator.RunReport{{RunID: it.RunID, Started: true, Deadline: o6Now().Add(time.Hour)}}
	for range 20 {
		h.turn(30 * time.Minute)
	}
	h.started("a run past its limit", 1)
	h.asks("a run past its limit", it.RunID)
}
