package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

var orchNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func healthySnap() *OrchestratorSnapshot {
	return &OrchestratorSnapshot{ReadAt: orchNow, Beat: orchNow.Add(-20 * time.Second), HasHealth: true,
		Health: orchestrator.Health{LastCycle: orchNow.Add(-time.Minute), Counts: orchestrator.HealthCounts{Active: 12, Landing: 2, NeedsPerson: 1}}}
}

func orchFrames(t *testing.T, s *OrchestratorSnapshot) (plain, screen, doc string) {
	t.Helper()
	v := MergeOrchestrator(View{Now: orchNow}, "belong", s)
	v = FilterRuns(FilterRepo(v, "r"), RunFilter{States: []string{"running"}})
	v, _ = Filter{}.Apply(v, func(string, string) bool { return false })
	var b bytes.Buffer
	if err := RenderPlain(&b, "belong", v, PlainOptions{}); err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(BuildJSON("belong", v))
	if err != nil {
		t.Fatal(err)
	}
	return b.String(), Render(v, RenderOptions{Width: 120, Project: "belong"}).String(), string(j)
}

func TestWatchHealthLine(t *testing.T) {
	open := healthySnap()
	open.Health.Breakers = map[string]orchestrator.BreakerHealth{
		"github":    {State: "open", OpenedAt: orchNow.Add(-4 * time.Minute), RetryAt: orchNow.Add(2 * time.Minute), LastError: "502 from\x1b[2J API"},
		"database":  {State: "", LastError: "old"},
		"cloud-run": {State: "closed"},
	}
	idle := healthySnap()
	idle.Health.LastCycle = orchNow.Add(-4 * time.Minute)
	for name, c := range map[string]struct {
		s    *OrchestratorSnapshot
		want string
	}{
		"healthy":              {healthySnap(), "● healthy   12 active, 2 landing, 1 needs you"},
		"breaker":              {open, "▲ degraded  github breaker open 4m00s (belong), retry in 2m00s, 502 from API"},
		"beating but no cycle": {idle, "▲ degraded  no cycle finished for 4m00s"},
		"no health yet":        {&OrchestratorSnapshot{ReadAt: orchNow, Beat: orchNow}, "▲ degraded  no finished cycle reported"},
	} {
		plain, screen, doc := orchFrames(t, c.s)
		if !strings.HasPrefix(plain, "Orchestrator  "+c.want+"\n") {
			t.Errorf("%s: plain frame:\n%s", name, plain)
		}
		if !strings.Contains(screen, c.want) {
			t.Errorf("%s: screen:\n%s", name, screen)
		}
		if !strings.Contains(doc, `"orchestrator":{"state":"`+strings.Fields(c.want)[1]+`"`) {
			t.Errorf("%s: json: %s", name, doc)
		}
	}
	stale := healthySnap()
	stale.ReadAt = orchNow.Add(-3 * time.Minute)
	for name, s := range map[string]*OrchestratorSnapshot{"no read": nil, "stale read": stale, "neither": {ReadAt: orchNow}} {
		plain, screen, doc := orchFrames(t, s)
		if strings.Contains(plain+screen, "Orchestrator") || strings.Contains(doc, "orchestrator") {
			t.Errorf("%s: a line was drawn:\n%s\n%s", name, plain, doc)
		}
	}
}

func TestWatchDeadDaemonIsDown(t *testing.T) {
	dead := healthySnap()
	dead.Beat = orchNow.Add(-4 * time.Minute)
	queued := []orchestrator.WorkItem{{ID: "a", Phase: orchestrator.PhaseQueued}}
	for want, s := range map[string]*OrchestratorSnapshot{
		"no heartbeat for 4m00s": dead,
		"no daemon holds":        {ReadAt: orchNow, HasHealth: true},
		"holds the lease":        {ReadAt: orchNow, Open: queued},
	} {
		if plain, _, _ := orchFrames(t, s); !strings.Contains(plain, "✖ down") || !strings.Contains(plain, want) {
			t.Errorf("want down, %q:\n%s", want, plain)
		}
	}
}

func TestWatchNeedsYou(t *testing.T) {
	s := healthySnap()
	s.Health.NeedsPerson = []orchestrator.HealthItem{{ID: "7", Reason: "review\x1b[2J failed", Action: "read the\x1b]0;x\a PR"}}
	s.Open = []orchestrator.WorkItem{
		{ID: "7", Phase: orchestrator.PhaseBlocked, Note: "listed once"},
		{ID: "8", Phase: orchestrator.PhaseBlocked, Note: "waits \x1b[31mon 7"},
		{ID: "9", Phase: orchestrator.PhaseRunning},
	}
	plain, screen, doc := orchFrames(t, s)
	for _, want := range []string{"needs you  7  review failed -> read the PR", "blocked    8  waits on 7"} {
		if !strings.Contains(plain, want) || !strings.Contains(screen, want) {
			t.Errorf("missing %q:\n%s\n%s", want, plain, screen)
		}
	}
	if strings.ContainsAny(plain+screen, "\x1b\a") {
		t.Errorf("an escape sequence reached the frame:\n%q", plain)
	}
	if strings.Contains(plain, "listed once") || strings.Contains(plain, "  9") {
		t.Errorf("an extra item:\n%s", plain)
	}
	if !strings.Contains(doc, `{"id":"8","kind":"blocked","reason":"waits on 7"}`) {
		t.Errorf("json: %s", doc)
	}
}

func TestWatchHealthLineRead(t *testing.T) {
	db := orchDB{
		"orchestrator/p/lease":  `{"holder":"20261224-120000-abcd","at":"2026-12-24T11:59:50Z"}`,
		"orchestrator/p/health": `{"last_cycle":"2026-12-24T11:59:00Z","new_field":1}`,
	}
	s, err := ReadOrchestrator(context.Background(), db, "p", orchNow)
	if err != nil || !s.HasHealth || s.Beat.IsZero() {
		t.Fatalf("read %+v, %v", s, err)
	}
	if l := orchestratorLine("p", &s, orchNow); l == nil || l.State != OrchHealthy {
		t.Fatalf("line %+v", l)
	}
}

const (
	staleLease = `{"holder":"20261224-120000-abcd","at":"2026-12-24T11:00:00Z"}`
	blockedDoc = `{"schema_version":SV,"agent_id":"p","role":"orchestrator","work_items":[{"id":"8","title":"t","repo":"acme/app","recipe":"default","rigor_tier":"small","brief":"b","depends_on":[],"phase":"blocked"}]}`
)

func readLine(t *testing.T, db orchDB) *OrchestratorLine {
	t.Helper()
	s, err := ReadOrchestrator(context.Background(), db, "p", orchNow)
	if err != nil {
		t.Fatal(err)
	}
	return orchestratorLine("p", &s, orchNow)
}

func TestWatchDeadDaemonIsDownWhenHealthReadFails(t *testing.T) {
	db := orchDB{"orchestrator/p/lease": staleLease, "orchestrator/p/health": "!"}
	if l := readLine(t, db); l == nil || l.State != OrchDown {
		t.Fatalf("line %+v", l)
	}
}

func TestWatchHealthLineSkipsOneBadItemNode(t *testing.T) {
	db := orchDB{"orchestrator/p/lease": staleLease, "orchestrator/p/state": `{"schema_version":"x"}`,
		"orchestrator/p/backlog": strings.Replace(blockedDoc, "SV", strconv.Itoa(orchestrator.SchemaVersion), 1)}
	if l := readLine(t, db); l == nil || len(l.Items) != 1 || l.Items[0].ID != "8" {
		t.Fatalf("line %+v", l)
	}
}

func TestWatchDeadDaemonIsDownWithUndecodableNode(t *testing.T) {
	for path, raw := range map[string]string{"orchestrator/p/health": `{"last_cycle":5}`, "orchestrator/p/state": `{"schema_version":"x"}`} {
		if l := readLine(t, orchDB{path: raw}); l == nil || l.State != OrchDown {
			t.Errorf("%s: line %+v", path, l)
		}
	}
}

func TestWatchHealthLineUnreadIsNotAbsent(t *testing.T) {
	for _, path := range []string{"orchestrator/p/health", "orchestrator/p/state", "orchestrator/p/backlog"} {
		if _, err := ReadOrchestrator(context.Background(), orchDB{path: "!"}, "p", orchNow); err == nil {
			t.Errorf("%s: no error", path)
		}
	}
}

// orchDB is a store by path; a value of "!" is a read that fails.
type orchDB map[string]string

func (d orchDB) Get(_ context.Context, path string, out any) (bool, error) {
	raw, ok := d[path]
	if !ok {
		return false, nil
	}
	if raw == "!" {
		return false, errors.New("connection reset")
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (d orchDB) GetETag(ctx context.Context, path string, out any) (string, bool, error) {
	found, err := d.Get(ctx, path, out)
	return "e", found, err
}

func (d orchDB) PutIfMatch(context.Context, string, string, any) error { return nil }

func (d orchDB) Keys(context.Context, string) ([]string, error) { return nil, nil }

func (d orchDB) ServerNow() (time.Time, bool) { return orchNow, true }

func TestWatchWaitingItems(t *testing.T) {
	s := healthySnap()
	s.Health.NeedsPerson = []orchestrator.HealthItem{{ID: "3", Reason: "asked"}}
	s.Health.Waiting = []orchestrator.WaitingItem{
		{Item: "1", State: "ready", HeldBy: "the github breaker"},
		{Item: "2", State: "ready", HeldBy: "the github breaker"},
		{Item: "3", State: "running", Overdue: true, Reason: "listed once"},
		{Item: "4", State: "review", Overdue: true, Reason: "its pull request\x1b[2J is open"},
		{Item: "5", State: "review", Reason: "in time"},
		{Item: "6", State: orchestrator.WaitJudge, Reason: "its next move is rework: no room"},
	}
	plain, screen, doc := orchFrames(t, s)
	for _, want := range []string{"held       2 waiting on the github breaker", "overdue    4  review: its pull request is open", "next move  6  its next move is rework: no room"} {
		if !strings.Contains(plain, want) || !strings.Contains(screen, want) {
			t.Errorf("missing %q:\n%s\n%s", want, plain, screen)
		}
	}
	if strings.Contains(plain, "listed once") || strings.Contains(plain, "in time") {
		t.Errorf("an extra item:\n%s", plain)
	}
	if !strings.Contains(doc, `{"id":"1","state":"ready","held_by":"the github breaker"}`) || strings.Contains(doc, "in time") {
		t.Errorf("json: %s", doc)
	}
}

func TestWatchCountsWhatWaitsForApproval(t *testing.T) {
	doc := strings.Replace(blockedDoc, "SV", strconv.Itoa(orchestrator.SchemaVersion), 1)
	l := readLine(t, orchDB{"orchestrator/p/state": doc})
	if l == nil {
		t.Fatal("no line")
	}
	l.ApproveCommand = "fugaro orchestrator approve --name night"
	if !strings.Contains(strings.Join(l.Lines(false), "\n"), "1 waiting for approval: fugaro orchestrator approve --name night") {
		t.Fatalf("line %+v", l)
	}
}

// TestOrchestratorLineMine: a person's lines are about the work they approved
// and the work nobody did; the state and what waits for approval are the
// project's.
func TestOrchestratorLineMine(t *testing.T) {
	s := healthySnap()
	s.Unapproved = 2
	s.ApprovedBy = map[string]string{"a1": "alex@example.com", "a2": "alex@example.com", "a3": "alex@example.com", "a4": "alex@example.com", "s1": "Sam@example.com", "s2": "sam@example.com"}
	s.Open = []orchestrator.WorkItem{{ID: "a1", Phase: orchestrator.PhaseBlocked}, {ID: "s1", Phase: orchestrator.PhaseBlocked}}
	s.Health.NeedsPerson = []orchestrator.HealthItem{{ID: "a2", Reason: "x"}, {ID: "n1", Reason: "x"}}
	s.Health.Waiting = []orchestrator.WaitingItem{
		{Item: "a3", State: "ready", HeldBy: "the github breaker"},
		{Item: "a4", State: "running", Overdue: true},
		{Item: "s2", State: "running", Overdue: true},
		{Item: "n2", State: "ready", HeldBy: "the github breaker"},
	}
	all := orchestratorLine("belong", s, orchNow)
	before := strings.Join(all.Lines(false), "\n")
	mine := all.Mine([]string{"sam@example.com"})

	var got []string
	for _, it := range mine.Items {
		got = append(got, it.ID)
	}
	for _, w := range mine.Waiting {
		got = append(got, w.ID)
	}
	if want := []string{"n1", "s1", "s2", "n2"}; !slices.Equal(got, want) {
		t.Fatalf("kept %v, want %v", got, want)
	}
	if mine.Detail != all.Detail || mine.Unapproved != 2 {
		t.Fatalf("the project's own line changed: %+v", mine)
	}
	if after := strings.Join(all.Lines(false), "\n"); after != before {
		t.Fatalf("the original line changed:\n%s\n%s", before, after)
	}
	if (*OrchestratorLine)(nil).Mine([]string{"sam@example.com"}) != nil {
		t.Fatal("no line became one")
	}
}

func TestHeldByApproverWording(t *testing.T) {
	s := healthySnap()
	stored := orchestrator.HeldByApprover + "alex@example.com starts it"
	s.Health.Waiting = []orchestrator.WaitingItem{{Item: "1", State: "ready", HeldBy: stored}, {Item: "2", State: "ready", HeldBy: stored}}
	plain, screen, doc := orchFrames(t, s)
	const want = "  held       2 for alex's orchestrator to start"
	if !strings.Contains(plain, want+"\n") || !strings.Contains(screen, want) {
		t.Fatalf("plain:\n%s\nscreen:\n%s", plain, screen)
	}
	if !strings.Contains(doc, stored) {
		t.Fatalf("the feed's text changed: %s", doc)
	}
}

// The approve command is there to copy, so a narrow screen wraps it.
func TestWatchWrapsALongApproveCommand(t *testing.T) {
	s := healthySnap()
	s.Unapproved = 1
	s.ApproveCommand = "fugaro orchestrator approve --name night --config /home/someone/a/long/way/down/fugaro.yaml --gcp-project last-word"
	v := MergeOrchestrator(View{Now: orchNow}, "belong", s)
	screen := Render(v, RenderOptions{Width: 80, Project: "belong"}).String()
	if !strings.Contains(strings.Join(strings.Fields(screen), " "), s.ApproveCommand) {
		t.Errorf("the command is cut:\n%s", screen)
	}
}
