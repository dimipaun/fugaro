package orchestrator_test

import (
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
)

func capsFor(names ...string) orchestrator.Caps {
	return withCaps(func(c *orchestrator.Caps) { c.Approvers = append([]string{}, names...) })
}

// A daemon starts, retries and re-issues only what its own person approved
// (#7364). The fixtures' approver is "owner".
func TestPlanStartsOnlyItsOwnPersonsWork(t *testing.T) {
	now := o6Now()
	at := now.Add(-3 * time.Hour)
	node := func(w orchestrator.WorkItem, its ...orchestrator.Intent) orchestrator.State {
		s := o6Node(t, now, w)
		s.Intents = its
		return s
	}
	failed, failedIt := o6FailedItem("wi-1", at, now.Add(-2*time.Hour))
	open, openIt := o6OpenItem("wi-1", "20261107-090000-abcd", at, now.Add(-2*time.Hour))
	for name, s := range map[string]orchestrator.State{
		"a launch":   node(o6Item("wi-1", orchestrator.PhaseQueued, at)),
		"a retry":    node(failed, failedIt),
		"a re-issue": node(open, openIt),
	} {
		t.Run(name, func(t *testing.T) {
			for _, mine := range []orchestrator.Caps{o6Caps(), capsFor("owner"), capsFor("git@example.com", "OWNER")} {
				onlyAction(t, orchestrator.Plan(s, orchestrator.RunView{}, mine, now))
			}
			for _, other := range []orchestrator.Caps{capsFor("teammate"), capsFor()} {
				if got := orchestrator.Plan(s, orchestrator.RunView{}, other, now); len(got) != 0 {
					t.Errorf("a daemon of %q plans %+v", other.Approvers, got)
				}
			}
		})
	}
}

// The retry's intent clears the approval, so the item keeps who gave it: a
// re-issue of that retry is still theirs alone, and a new approval clears it.
func TestSpentApprovalKeepsItsApprover(t *testing.T) {
	now := o6Now()
	s := bumpState(t, now, 2)
	w, _ := s.Item("wi-1")
	if w.Approved != nil || w.SpentApprovalBy != "owner" {
		t.Fatalf("approved %+v, spent by %q", w.Approved, w.SpentApprovalBy)
	}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t, "../../schemas/orchestrator-state.schema.json").Validate(jsonValue(t, raw)); err != nil {
		t.Fatalf("the state schema refuses it: %v", err)
	}

	again := mustApply(t, s, orchestrator.Person, "teammate", now.Add(time.Minute), approveOp("wi-1", orchestrator.SpecDigest(w)))
	if w, _ := again.Item("wi-1"); w.SpentApprovalBy != "" || w.Approved.By != "teammate" {
		t.Errorf("after a new approval: %+v, spent by %q", w.Approved, w.SpentApprovalBy)
	}

	later := now.Add(3 * time.Hour)
	open, it := o6OpenItem("wi-1", "20261107-090000-abcd", now, now)
	open.Approved, open.SpentApprovalAt, open.SpentApprovalBy = nil, &it.ApprovalAt, "owner"
	n := o6Node(t, later, open)
	n.Intents = []orchestrator.Intent{it}
	onlyAction(t, orchestrator.Plan(n, orchestrator.RunView{}, capsFor("owner"), later))
	if got := orchestrator.Plan(n, orchestrator.RunView{}, capsFor("teammate"), later); len(got) != 0 {
		t.Errorf("a teammate's daemon plans %+v", got)
	}
}

func TestMigrateV7KeepsASpentApproval(t *testing.T) {
	now := o6Now()
	s := bumpState(t, now, 2)
	s.SchemaVersion, s.WorkItems[0].SpentApprovalBy = 7, ""
	got, changed := orchestrator.Migrate(s)
	if !changed || got.SchemaVersion != orchestrator.SchemaVersion || got.WorkItems[0].SpentApprovalAt == nil {
		t.Fatalf("changed %v, %+v", changed, got.WorkItems[0])
	}
	if err := orchestrator.ValidateState(got); err != nil {
		t.Fatal(err)
	}
}

// The ladder's runs are under the approval too.
func TestLadderLeavesATeammatesItem(t *testing.T) {
	now := o6Now()
	for name, tc := range map[string]struct {
		me   string
		want int
	}{"its own": {"owner", 1}, "a teammate's": {"teammate", 0}} {
		t.Run(name, func(t *testing.T) {
			w, its := spentOn(t, "wi-1", now, nil)
			w.SpentApprovalBy = "owner"
			h, l := ladderTick(t, stack(t, now, []orchestrator.WorkItem{w}, its), now, "20261107-120000-c0de")
			h.tick.Caps.Approvers = []string{tc.me}
			l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
			h.step()
			if len(l.launched) != tc.want {
				t.Errorf("launched %+v, want %d", l.launched, tc.want)
			}
		})
	}
}

func TestBumpLeavesATeammatesItem(t *testing.T) {
	for me, want := range map[string]int{"owner": 1, "teammate": 0} {
		h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
		h.tick.Caps.Approvers = []string{me}
		h.step()
		if len(f.got) != want {
			t.Errorf("a daemon of %s started %d bump(s), want %d", me, len(f.got), want)
		}
	}
}

func TestStalledStepLeavesATeammatesItem(t *testing.T) {
	now := o6Now()
	for me, want := range map[string]int{"owner": 1, "teammate": 0} {
		w, it := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now, "20261107-120500-ff01")
		seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
		h.tick.Stalled = seams.seams()
		h.tick.Caps.Approvers = []string{me}
		h.step()
		if len(seams.asked) != want || len(seams.launch) != want {
			t.Errorf("a daemon of %s read %v and started %d follow-up(s), want %d", me, seams.asked, len(seams.launch), want)
		}
	}
}

func TestATeammatesRunTakesNoneOfMySlots(t *testing.T) {
	now := o6Now()
	theirs, attempt := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
	theirs.Phase = orchestrator.PhaseRunning
	attempt.Outcome = ""
	mine := workItemOf("wi-2")
	mine.Approved = &orchestrator.Approval{By: "me", At: now.Add(-time.Minute), SpecDigest: orchestrator.SpecDigest(mine), Attempts: orchestrator.ApprovalAttempts}
	for _, tc := range []struct {
		me   []string
		want int
	}{{[]string{"me"}, 1}, {[]string{"me", "owner"}, 0}} {
		h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{theirs, mine}, []orchestrator.Intent{attempt}), now, "20261107-120500-ff01")
		h.tick.Caps.MaxRunning = 1
		h.tick.Caps.Approvers = tc.me
		h.step()
		if w, _ := h.state().Item("wi-2"); w.Attempts != tc.want {
			t.Errorf("as %v the cycle started wi-2 %d time(s), want %d", tc.me, w.Attempts, tc.want)
		}
	}
}

// The end of a teammate's backlog run is their daemon's to record and tell, until
// the run's own limit has passed.
func TestATeammatesBacklogRunIsTheirsToEnd(t *testing.T) {
	now := o6Now()
	const run = "20261107-090000-abcd"
	for name, tc := range map[string]struct {
		me       string
		deadline time.Time
		own      bool
		folded   int
		told     int
	}{
		"its approver's daemon":          {me: "owner", deadline: now.Add(time.Hour), folded: 1, told: 1},
		"a teammate's":                   {me: "teammate", deadline: now.Add(time.Hour)},
		"a teammate's, past the limit":   {me: "teammate", deadline: now.Add(-time.Minute), folded: 1},
		"a teammate's, in the own queue": {me: "teammate", deadline: now.Add(time.Hour), own: true, folded: 1, told: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := gcpfake.NewRTDB(t)
			db := rtdbClient(t, f)
			w, it := o6OpenItem("wi-1", run, now.Add(-3*time.Hour), now.Add(-2*time.Hour))
			held := o6Node(t, now, w)
			held.Intents = []orchestrator.Intent{it}
			main, backlog := o6Node(t, now), held
			if tc.own {
				main, backlog = held, o6Node(t, now)
			}
			sink := &tickSink{}
			state := cg4SeedNode(t, db, moveTo, orchestrator.ShardState, main)
			backlog.AgentID = moveFrom
			shared, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: db, AgentID: moveTo, Role: orchestrator.RoleOrchestrator, Shard: orchestrator.ShardBacklog})
			if err != nil {
				t.Fatal(err)
			}
			_, etag, err := shared.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := shared.Save(t.Context(), backlog, etag); err != nil {
				t.Fatal(err)
			}
			tick := &orchestrator.Tick{
				Store: state, Nodes: []orchestrator.Store{shared},
				Runs: &tickReader{reports: []orchestrator.RunReport{{
					RunID: run, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded, Deadline: tc.deadline,
				}}},
				Launcher: &o6Launcher{}, Mint: (&o6Mint{t: t}).mint, Caps: capsFor(tc.me), Now: clockAt(now), Notifier: sink,
			}
			rep, err := tick.Step(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if rep.Folded != tc.folded || len(sink.got) != tc.told {
				t.Errorf("recorded %d end(s) and told %+v, want %d and %d", rep.Folded, sink.got, tc.folded, tc.told)
			}
		})
	}
}
