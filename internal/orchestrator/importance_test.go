package orchestrator_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
)

// The ladder tests (E11) plan over the same clock, caps and items the launcher
// tests do (launch_test.go): what is new here is the follow-up a person filed
// the item from, which the daemon reads beside the runs (RunView.FollowUps),
// and the spend a rung's launch is bounded by.

// follower is the view with one item's follow-up in it. A view that says
// nothing about an item is a view of an item that is not a follow-up at all,
// which is what a new work item is.
func follower(id string, f orchestrator.FollowUp) orchestrator.RunView {
	return orchestrator.RunView{FollowUps: map[string]orchestrator.FollowUp{id: f}}
}

// finding is a scored finding in the shape the reviewer writes one.
func finding(l, i, f int, c rigor.Class) rigor.Score {
	return rigor.Score{Likelihood: l, Impact: i, FixCost: f, Class: c}
}

// atRung is the ledger of an item the ladder has walked to one rung, with the
// outer runs the executor has already spent on it.
func atRung(now time.Time, rung escalation.Rung, outer int) *orchestrator.Escalation {
	e := ledger(rung, outer, step("", rung, escalation.ReasonAge, now.Add(-2*time.Hour), ""))
	return &e
}

// atRung1 is the ledger of an item at the ladder's floor, where it goes back to
// its normal recipe loop.
func atRung1(now time.Time, outer int) *orchestrator.Escalation {
	return atRung(now, escalation.R1, outer)
}

// twoAttempts is the intents of an item whose approval covers two attempts and
// spent both: the first attempt and the retry it covered, each one a run of the
// spec the approval was given over.
func twoAttempts(id string, approvalAt, at time.Time, w orchestrator.WorkItem) []orchestrator.Intent {
	digest := orchestrator.SpecDigest(w)
	return []orchestrator.Intent{
		{
			ID:         orchestrator.IntentID(id, 1),
			RunID:      "20261107-090000-aaaa",
			SpecDigest: digest,
			ApprovalAt: approvalAt.UTC(),
			At:         at.UTC(),
			Outcome:    orchestrator.OutcomeFailed,
		},
		{
			ID:         orchestrator.IntentID(id, 2),
			RunID:      "20261107-100000-bbbb",
			SpecDigest: digest,
			ApprovalAt: approvalAt.UTC(),
			At:         at.Add(time.Minute).UTC(),
			Outcome:    orchestrator.OutcomeFailed,
		},
	}
}

// TestImportanceNeverApproves is G6 and F21: importance sorts and notifies, and
// it approves nothing. An item no person has approved is one the launcher holds
// nothing for however important the follow-up behind it is — the approval is
// the only road in — and the same item approved is launched, so what the test
// pins is the approval and not an importance the launcher failed to read.
//
// Mutation: let an important follow-up stand in for a standing approval (plan
// the launch when Approved is nil and the reading is important) and the first
// plan below holds a launch.
func TestImportanceNeverApproves(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Hour)
	security := orchestrator.FollowUp{
		Importance: task.ImportanceImportant,
		Scores:     []rigor.Score{finding(1, 5, 4, rigor.Security)},
	}
	pending := workItemOf("wi-1")
	view := follower("wi-1", security)

	s := o6Node(t, now, pending)
	if got := orchestrator.Plan(s, view, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan holds %+v for an item nobody approved, and importance is not an approval", got)
	}
	queue := orchestrator.Queue(s, view)
	if len(queue) != 1 || queue[0].ID != "wi-1" {
		t.Fatalf("the person's queue is %+v, and the important follow-up is one of the items waiting on them", queue)
	}

	s = o6Node(t, now, o6ApprovedBy(pending, at))
	a := onlyAction(t, orchestrator.Plan(s, view, o6Caps(), now))
	if a.Kind != orchestrator.ActionLaunch || a.ItemID != "wi-1" {
		t.Fatalf("the plan over the approved item is %+v, not the launch of it", a)
	}
	if got := orchestrator.Queue(s, view); len(got) != 0 {
		t.Fatalf("the queue holds %+v, and an item a person has approved is not one waiting for them", got)
	}
}

// TestLauncherOrdersImportantFirst is D2040 read at the launcher: an important
// follow-up is planned ahead of new work and ahead of a minor one, so a cycle
// that may start one run spends it on the work that matters most rather than on
// whichever item the state happens to declare first. Everything that is not an
// important follow-up keeps the state's own order, which is a person's.
//
// The queue a person reads is the same order over the items waiting on them, so
// that what they are asked for first is what the daemon would start first.
//
// Mutation: drop the sort from planOrder and the plan holds the item declared
// first, which is new work.
func TestLauncherOrdersImportantFirst(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Hour)
	items := []orchestrator.WorkItem{
		o6Item("wi-new", orchestrator.PhaseQueued, at),
		o6Item("wi-minor", orchestrator.PhaseQueued, at),
		o6Item("wi-important", orchestrator.PhaseQueued, at),
		o6Item("wi-other", orchestrator.PhaseQueued, at),
	}
	s := o6Node(t, now, items...)
	view := follower("wi-minor", orchestrator.FollowUp{Importance: task.ImportanceMinor})
	view.FollowUps["wi-important"] = orchestrator.FollowUp{
		Importance: task.ImportanceImportant,
		Scores:     []rigor.Score{finding(1, 5, 3, rigor.DataLoss)},
	}

	want := []string{"wi-important", "wi-new", "wi-minor", "wi-other"}
	got := orchestrator.Plan(s, view, o6Caps(), now)
	if ids := actionIDs(got); !slices.Equal(ids, want) {
		t.Fatalf("the plan is %v, and the important follow-up goes first: %v", ids, want)
	}

	one := orchestrator.Plan(s, view, withCaps(func(c *orchestrator.Caps) { c.MaxPerCycle = 1 }), now)
	if ids := actionIDs(one); !slices.Equal(ids, want[:1]) {
		t.Fatalf("the cycle's one run went to %v, and it belongs to the important follow-up", ids)
	}

	pending := o6Node(t, now,
		workItemOf("wi-p-minor"),
		workItemOf("wi-p-important"),
		o6Item("wi-p-approved", orchestrator.PhaseQueued, at),
	)
	waiting := follower("wi-p-important", orchestrator.FollowUp{Importance: task.ImportanceImportant})
	waiting.FollowUps["wi-p-minor"] = orchestrator.FollowUp{Importance: task.ImportanceMinor}
	queue := orchestrator.Queue(pending, waiting)
	if ids := itemIDs(queue); !slices.Equal(ids, []string{"wi-p-important", "wi-p-minor"}) {
		t.Fatalf("the person's queue is %v, and it is the items waiting on them, important first", ids)
	}
}

// TestImportanceRuleSecurityOrImpact5IsImportant is D2040's deterministic rule,
// the one the launcher reads where no judge classified the follow-up: a finding
// of the security or data-loss class, or one at the top of the impact scale.
// The judge's own mark wins where there is one — it is the classification
// D2040 says the rule stands in for — and a follow-up nobody classified and
// nobody could score is important too: the rule cannot place it, and the strict
// answer is the one that puts it in front of a person rather than behind new
// work. Nothing here approves anything: the answer is a sorting key (G6).
func TestImportanceRuleSecurityOrImpact5IsImportant(t *testing.T) {
	cases := []struct {
		name string
		f    orchestrator.FollowUp
		want bool
	}{
		{
			name: "the judge said important",
			f:    orchestrator.FollowUp{Importance: task.ImportanceImportant},
			want: true,
		},
		{
			name: "the judge said minor, whatever the score",
			f: orchestrator.FollowUp{
				Importance: task.ImportanceMinor,
				Scores:     []rigor.Score{finding(1, 5, 4, rigor.Security)},
			},
			want: false,
		},
		{
			name: "security",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{finding(1, 2, 5, rigor.Security)}},
			want: true,
		},
		{
			name: "data loss",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{finding(1, 3, 1, rigor.DataLoss)}},
			want: true,
		},
		{
			name: "an impact of five",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{finding(1, 5, 1, rigor.Correctness)}},
			want: true,
		},
		{
			name: "a scored finding below both",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{finding(2, 2, 1, rigor.Maintainability)}},
			want: false,
		},
		{
			name: "one important finding among mild ones",
			f: orchestrator.FollowUp{Scores: []rigor.Score{
				finding(1, 1, 1, rigor.Cosmetic),
				finding(3, 5, 2, rigor.Correctness),
			}},
			want: true,
		},
		{
			name: "no classification at all",
			f:    orchestrator.FollowUp{},
			want: true,
		},
		{
			name: "a finding nobody scored",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{{Class: rigor.Correctness}}},
			want: true,
		},
		{
			name: "a score outside the scale",
			f:    orchestrator.FollowUp{Scores: []rigor.Score{finding(1, 9, 1, rigor.Correctness)}},
			want: true,
		},
		{
			name: "an unscored finding beside a mild one",
			f: orchestrator.FollowUp{Scores: []rigor.Score{
				finding(2, 1, 1, rigor.Cosmetic),
				{Class: rigor.Maintainability},
			}},
			want: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.f.Important(); got != c.want {
				t.Fatalf("Important() is %v for %+v, and this release reads it as %v", got, c.f, c.want)
			}
		})
	}
}

// TestApprovalAttemptsCountNormalRunsOnly is G15 at the launcher: the runs the
// ladder of an earlier release spent are counted apart from the attempts a person's
// approval covers.
// A run of another recipe the ladder launched — rung 0's rebase, the one rung
// 2, the judge — is the ledger's count and never one of the approval's two, so
// it does not answer the retry. One recorded as an intent does take one of the
// task's runs.
func TestApprovalAttemptsCountNormalRunsOnly(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Hour)
	item, first := o6FailedItem("wi-1", at, now.Add(-30*time.Minute))
	item.Escalation = atRung1(now.Add(-2*time.Hour), 3)
	s := o6Node(t, now, item)
	s.Intents = []orchestrator.Intent{first}

	a := onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now))
	if a.Kind != orchestrator.ActionRetry || a.Attempt != 2 {
		t.Fatalf("the plan is %+v, and the ladder's three runs are not the person's two attempts", a)
	}
	if got := orchestrator.AttemptsUnder(s, "wi-1", at); got != 1 {
		t.Fatalf("AttemptsUnder is %d, and one attempt of the approval's two is committed", got)
	}

	// The same item with a ladder run the daemon recorded as an intent: a rebase
	// the executor launched under the same approval. Every run counts, so the two
	// runs an approval from before the limit covers are used.
	rebase := item
	rebase.Recipe = "rebase"
	s.Intents = append(s.Intents, orchestrator.Intent{
		ID:         orchestrator.IntentID("wi-1", 2),
		RunID:      "20261107-105000-cccc",
		SpecDigest: orchestrator.SpecDigest(rebase),
		ApprovalAt: at.UTC(),
		At:         now.Add(-20 * time.Minute),
		Outcome:    orchestrator.OutcomeSucceeded,
	})
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan holds %+v past the approval's two runs", got)
	}
}

// A ladder run recorded under an approval from before the limit is the second of
// its two runs: the plan and the write that records an attempt count it alike.
func TestRetryOverALadderRunIsRefusedByTheWriteSide(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Hour)
	item, first := o6FailedItem("wi-1", at, now.Add(-30*time.Minute))
	item.Escalation = atRung1(now.Add(-2*time.Hour), 1)
	rebase := item
	rebase.Recipe = "rebase"
	// The item the two attempts leave: the second is the rebase the executor
	// launched, so the item carries that attempt and its run id.
	item.Attempts = 2
	item.RunID = "20261107-105000-cccc"
	s := o6Node(t, now, item)
	s.Intents = []orchestrator.Intent{first, {
		ID:         orchestrator.IntentID("wi-1", 2),
		RunID:      "20261107-105000-cccc",
		SpecDigest: orchestrator.SpecDigest(rebase),
		ApprovalAt: at.UTC(),
		At:         now.Add(-20 * time.Minute),
		Outcome:    orchestrator.OutcomeSucceeded,
	}}

	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan holds %+v past the approval's two runs", got)
	}
	a := launchAction(s)
	a.Kind, a.IntentID, a.Attempt, a.ApprovalAt = orchestrator.ActionRetry, orchestrator.IntentID("wi-1", 3), 3, at
	if got := orchestrator.AttemptsUnder(s, "wi-1", at); got != 2 {
		t.Fatalf("AttemptsUnder is %d, and the two attempts under the approval are what the write side counts", got)
	}

	o := newO6Starter(t, s, now, "20261107-130000-aaaa")
	err := o.run(a)
	if !errors.Is(err, orchestrator.ErrActorNotAllowed) || !strings.Contains(err.Error(), "the approval covers") {
		t.Fatalf("the write answered the plan's retry with %v, and what it counts is every attempt under the approval", err)
	}
	if o.wrote || o.s.Rev != s.Rev || len(o.l.started) != 0 {
		t.Fatalf("the refused retry wrote %v and started %v", o.wrote, o.l.started)
	}
}

// actionIDs is the items a plan acts on, in the order it acts on them.
func actionIDs(actions []orchestrator.Action) []string {
	ids := make([]string, 0, len(actions))
	for _, a := range actions {
		ids = append(ids, a.ItemID)
	}
	return ids
}

// itemIDs is a list of items as the ids they carry.
func itemIDs(items []orchestrator.WorkItem) []string {
	ids := make([]string, 0, len(items))
	for _, w := range items {
		ids = append(ids, w.ID)
	}
	return ids
}
