package cli

//fugaro:labels breaker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// An open breaker decision is the pause nobody can see: it holds the resume
// pass and every launch, and until this change nothing in `fugaro doctor`,
// `fugaro runs ls` or the session-start brief said so. These pin the one line
// each of the three surfaces prints, the question it names, and the silence
// when the question has been answered or has lifted itself.

// breakerStateAt seeds an id's state the way the daemon would: a breaker
// question, written by the daemon (the only class
// applyDecisionAdd admits the breaker prefix from).
func breakerStateAt(t *testing.T, id string, at time.Time) orchestrator.State {
	t.Helper()
	s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: id, Role: orchestrator.RoleOrchestrator}
	op := orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID:       orchestrator.BreakerDecisionID + "-other-" + at.UTC().Format("20060102T150405Z"),
		Question: "The orchestrator has stopped starting work. What should it do?", WaitingOn: orchestrator.OnPerson,
	}}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{op}},
		orchestrator.Actor{Class: orchestrator.Daemon, Name: "daemon", Now: at})
	if err != nil {
		t.Fatalf("seeding the breaker question: %v", err)
	}
	return next
}

// seedBreakerNode writes one breaker-questioned state into the fixture's
// database, so doctor's own read finds it.
func seedBreakerNode(t *testing.T, f *budgetFixture, at time.Time) orchestrator.State {
	t.Helper()
	s := breakerStateAt(t, orchestratorTestID, at)
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	return s
}

// doctorBreakerAt runs the check at one server clock.
func doctorBreakerAt(t *testing.T, f *budgetFixture, at time.Time) []doctorCheck {
	t.Helper()
	old := budgetNow
	budgetNow = func() time.Time { return at }
	t.Cleanup(func() { budgetNow = old })
	lc := &localcfg.Config{Name: orchestratorTestProject, User: "someone@example.com", Budget: &localcfg.Budget{RTDBURL: f.db.URL}, Endpoints: localcfg.Endpoints{NoAuth: true}}
	return doctorOrchestratorBreaker(context.Background(), lc)
}

// TestDoctorNamesAnOpenBreaker: a breaker question an hour old is a finding —
// the pause that otherwise prints nowhere — whose one line carries its age and
// the one command that answers it, under the message budget.
func TestDoctorNamesAnOpenBreaker(t *testing.T) {
	f := newOrchestratorFixture(t)
	at := orchestratorTestNow
	s := seedBreakerNode(t, f, at.Add(-14*24*time.Hour))
	d, ok := orchestrator.OpenBreaker(s, at)
	if !ok {
		t.Fatal("the seeded node carries no breaker question")
	}

	checks := doctorBreakerAt(t, f, at)
	if len(checks) != 1 {
		t.Fatalf("doctor printed %d checks, want one line for the open breaker", len(checks))
	}
	c := checks[0]
	if c.ID != "orchestrator-breaker" || c.Severity != "warning" || c.OK {
		t.Fatalf("the check is %+v, want a warning, not ok", c)
	}
	if !strings.Contains(c.Problem, d.ID) {
		t.Errorf("the check does not name the decision to answer: %q, want %q", c.Problem, d.ID)
	}
	if !strings.Contains(c.Problem, "(14 days)") {
		t.Errorf("the check does not carry the question's age: %q", c.Problem)
	}
	if !strings.Contains(c.Fix, "fugaro orchestrator answer "+d.ID) {
		t.Errorf("the fix does not name the runnable command that answers it: %q", c.Fix)
	}
	if !doctorIsFinding(c) {
		t.Error("an open breaker is not counted as a finding: the pause would pass a clean doctor in silence")
	}
	for _, line := range strings.Split(strings.TrimRight(doctorItemText(c), "\n"), "\n") {
		if len(line) > 140 {
			t.Errorf("the line is %d characters, over the message budget:\n%s", len(line), line)
		}
	}
}

// TestDoctorShowsAFreshBreakerAsInfo: a question under an hour old is still
// shown — it is the pause and the one thing to do about it — but at info, so a
// trip that just happened does not fail --strict.
func TestDoctorShowsAFreshBreakerAsInfo(t *testing.T) {
	f := newOrchestratorFixture(t)
	at := orchestratorTestNow
	seedBreakerNode(t, f, at.Add(-5*time.Minute))

	checks := doctorBreakerAt(t, f, at)
	if len(checks) != 1 || checks[0].Severity != "info" || checks[0].OK {
		t.Fatalf("a fresh breaker reads %+v, want one info line", checks)
	}
	if !doctorIsFinding(checks[0]) {
		t.Error("a fresh breaker is not shown: a question nobody can see is what this line exists to fix")
	}
}

// TestDoctorIsSilentWhenTheBreakerIsAnsweredOrLifted: a resolved question is
// not the pause, and a workspace's question past its window lifts itself — so
// neither is a finding. Doctor prints nothing rather than a line that outlives
// the hold.
func TestDoctorIsSilentWhenTheBreakerIsAnsweredOrLifted(t *testing.T) {
	f := newOrchestratorFixture(t)
	at := orchestratorTestNow

	s := seedBreakerNode(t, f, at.Add(-14*24*time.Hour))
	d, ok := orchestrator.OpenBreaker(s, at)
	if !ok {
		t.Fatal("the seeded node carries no breaker question")
	}
	resolved, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{
		{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{ID: d.ID, Answer: "carry on"}},
	}}, orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: at})
	if err != nil {
		t.Fatalf("answering the seeded question: %v", err)
	}
	raw, err := orchestrator.EncodeState(resolved)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	if checks := doctorBreakerAt(t, f, at); len(checks) != 0 {
		t.Errorf("doctor printed %+v for an answered breaker, want nothing", checks)
	}

	// A workspace's question is the pause only inside its window.
	op, ok := orchestrator.WorkspaceDecision(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator}, at.Add(-14*24*time.Hour), "the workspace is stopped")
	if !ok {
		t.Fatal("the workspace's refusal raised no question")
	}
	ws, err := orchestrator.Apply(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator},
		orchestrator.Patch{BaseRev: 0, Ops: []orchestrator.Op{op}}, orchestrator.Actor{Class: orchestrator.Daemon, Name: "daemon", Now: at.Add(-14 * 24 * time.Hour)})
	if err != nil {
		t.Fatalf("seeding the workspace question: %v", err)
	}
	wraw, err := orchestrator.EncodeState(ws)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(wraw))
	if checks := doctorBreakerAt(t, f, at); len(checks) != 0 {
		t.Errorf("doctor printed %+v for a workspace question past its window, want nothing", checks)
	}
}

// TestDoctorOfflineSkipsTheBreakerCheck pins the offline skip beside the other
// database reads: --offline reaches no node, so it must say why rather than
// report the question absent.
func TestDoctorOfflineSkipsTheBreakerCheck(t *testing.T) {
	_, dir := doctorCleanRig(t, nil)
	out, _, err := execute(t, "doctor", "--offline", "--json", "--dir", dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var o struct {
		Checks []doctorOfflineCheck `json:"checks"`
	}
	if jerr := json.Unmarshal([]byte(out), &o); jerr != nil {
		t.Fatalf("json: %v\n%s", jerr, out)
	}
	c, ok := doctorCheckByIDOffline(o.Checks, "orchestrator-breaker")
	if !ok || !c.Skipped || c.OK {
		t.Fatalf("orchestrator-breaker = %+v (present %v), want skipped and not ok: --offline reads no database", c, ok)
	}
	if !strings.Contains(c.Problem, "database") {
		t.Errorf("the skip does not say it reads no database: %q", c.Problem)
	}
}

func doctorCheckByIDOffline(checks []doctorOfflineCheck, id string) (doctorOfflineCheck, bool) {
	for _, c := range checks {
		if c.ID == id {
			return c, true
		}
	}
	return doctorOfflineCheck{}, false
}

// seedBreakerBrief writes a cached brief the daemon would have written for a
// node holding a breaker question, into this machine's cache directory, and
// returns the decision's id.
func seedBreakerBrief(t *testing.T, id string, at, asked time.Time) string {
	t.Helper()
	s := breakerStateAt(t, id, asked)
	d, ok := orchestrator.OpenBreaker(s, at)
	if !ok {
		t.Fatal("the seeded node carries no breaker question")
	}
	seedBriefText(t, id, at, (orchestrator.Brief{State: s, Now: at}).String())
	return d.ID
}

// seedWorkspaceBrief writes a cached brief for a node holding a workspace's
// question, which lifts itself after WorkspacePauseWindow.
func seedWorkspaceBrief(t *testing.T, id string, at, asked time.Time) string {
	t.Helper()
	s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: id, Role: orchestrator.RoleOrchestrator}
	op, ok := orchestrator.WorkspaceDecision(s, asked, "the workspace is stopped")
	if !ok {
		t.Fatal("the workspace's refusal raised no question")
	}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{op}},
		orchestrator.Actor{Class: orchestrator.Daemon, Name: "daemon", Now: asked})
	if err != nil {
		t.Fatalf("seeding the workspace question: %v", err)
	}
	seedBriefText(t, id, at, (orchestrator.Brief{State: next, Now: at}).String())
	return op.Decision.ID
}

// seedBriefText writes one brief into this machine's cache directory.
func seedBriefText(t *testing.T, id string, at time.Time, brief string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "fugaro", "orchestrator")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(map[string]any{"schema_version": 1, "brief": brief, "written_at": at.UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), doc, 0o600); err != nil {
		t.Fatal(err)
	}
}

// pausedRunFor seeds one paused run of the fixture's project.
func pausedRunFor(t *testing.T, f *cloudFixture, id string) {
	t.Helper()
	exec := seedRun(t, f, id, "", "", true)
	pausedRunRecord(t, f, id, exec)
}

// TestRunsLsPrintsTheBreakerLineBesideAPausedRun: the listing's paused runs are
// what an open breaker is holding, so the one line that names the pause is
// printed on stderr for a person and into the document's notes for --json — and
// it adds no network read: it comes from this machine's cached brief alone.
func TestRunsLsPrintsTheBreakerLineBesideAPausedRun(t *testing.T) {
	f := newCloudFixture(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	lsNow = func() time.Time { return at }

	pausedRunFor(t, f, "20261207-090000-abcd")
	id := seedBreakerBrief(t, orchestratorTestID, at, at.Add(-14*24*time.Hour))

	_, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("runs ls: %v", err)
	}
	if !strings.Contains(errOut, id+" holds the daemon (14 days)") {
		t.Errorf("runs ls did not print the breaker line on stderr:\n%s", errOut)
	}
	if !strings.Contains(errOut, "fugaro orchestrator answer "+id) {
		t.Errorf("the line does not name the runnable command that answers it:\n%s", errOut)
	}

	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatalf("runs ls --json: %v", err)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, id) && strings.Contains(w, "orchestrator answer") {
			found = true
		}
	}
	if !found {
		t.Errorf("runs ls --json does not carry the breaker line in its notes: %+v", got.Warnings)
	}
}

// TestRunsLsLetsAWorkspaceBreakerLiftItself: a workspace's question is the
// pause only inside its window, so a cached brief the daemon wrote before the
// window passed must not keep runs ls printing a hold nobody is under — the
// line is the pause, and it cannot outlive it.
func TestRunsLsLetsAWorkspaceBreakerLiftItself(t *testing.T) {
	f := newCloudFixture(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	lsNow = func() time.Time { return at }

	pausedRunFor(t, f, "20261207-090000-abcd")
	asked := at.Add(-2 * orchestrator.WorkspacePauseWindow)
	seedWorkspaceBrief(t, "aurora", at, asked)

	_, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("runs ls: %v", err)
	}
	if strings.Contains(errOut, "holds the daemon") {
		t.Errorf("runs ls printed a workspace breaker past its window:\n%s", errOut)
	}
}

// TestRunsLsNotesAnUnreadBreakerCheckInJSON: a stalled listing whose cached
// brief cannot be read is not the same as one with no breaker, so --json says
// which it was in its notes — and stderr, for a person watching the rows, stays
// silent.
func TestRunsLsNotesAnUnreadBreakerCheckInJSON(t *testing.T) {
	f := newCloudFixture(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	lsNow = func() time.Time { return at }

	pausedRunFor(t, f, "20261207-090000-abcd")

	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatalf("runs ls --json: %v", err)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "could not be read") {
			found = true
		}
	}
	if !found {
		t.Errorf("runs ls --json does not note that the breaker check was skipped: %+v", got.Warnings)
	}

	_, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("runs ls: %v", err)
	}
	if strings.Contains(errOut, "could not be read") {
		t.Errorf("runs ls printed the skipped-check note on stderr:\n%s", errOut)
	}
}

// TestRunsLsIsSilentAboutTheBreakerWithNoCache: the listing adds no read of its
// own, so a machine whose daemon has never cached a brief says nothing — the
// silence is the cause, not a second node read.
func TestRunsLsIsSilentAboutTheBreakerWithNoCache(t *testing.T) {
	f := newCloudFixture(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	lsNow = func() time.Time { return at }

	pausedRunFor(t, f, "20261207-090000-abcd")

	_, errOut, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatalf("runs ls: %v", err)
	}
	if strings.Contains(errOut, "breaker") {
		t.Errorf("runs ls printed a breaker line with no cached brief:\n%s", errOut)
	}
}

// TestBreakerNoticeAsksNoAnswerToRestart: neither a retired question nor a
// workspace's pause tells anyone to answer in order to restart work.
func TestBreakerNoticeAsksNoAnswerToRestart(t *testing.T) {
	retired := orchestrator.BreakerDecisionID + "-20261107T110000Z"
	if got := breakerNotice(retired, "14 days"); strings.Contains(got, "orchestrator answer") || !strings.Contains(got, "nothing to answer") {
		t.Errorf("a retired question reads %q", got)
	}
	ws := orchestrator.WorkspaceDecisionID + "-20261107T110000Z"
	got := breakerNotice(ws, "59m")
	if !strings.Contains(got, "lifts itself") || !strings.Contains(got, "fugaro orchestrator answer "+ws) {
		t.Errorf("a workspace pause reads %q", got)
	}
}
