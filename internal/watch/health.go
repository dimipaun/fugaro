package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runview"
)

// The orchestrator's line in watch (docs/orchestrator-reliability/spec.md §11).
// The reader judges, not the daemon: a dead daemon cannot say it is down (R2).

const (
	// orchestratorStale is how old a lease beat or a finished cycle may be.
	orchestratorStale = 3 * time.Minute
	// snapshotStale is how long a read stands: past it the line is unknown, so
	// a reader that lost the database never calls a live daemon down.
	snapshotStale = 2 * time.Minute
)

// The line's three states.
const (
	OrchHealthy  = "healthy"
	OrchDegraded = "degraded"
	OrchDown     = "down"
)

// OrchestratorDB is what the line is read through; *rtdb.Client is one.
type OrchestratorDB interface {
	orchestrator.CAS
	orchestrator.Reader
	orchestrator.Keys
}

// OrchestratorSnapshot is one read of what the line is judged from.
type OrchestratorSnapshot struct {
	ReadAt    time.Time
	Beat      time.Time // the lease's last beat; zero when nobody holds it
	Health    orchestrator.Health
	HasHealth bool
	Open      []orchestrator.WorkItem // every node's unfinished items
	// ApprovedBy is who approved each item, finished and failed ones too: the
	// daemon's own lists may name those.
	ApprovedBy map[string]string
	// Unapproved is how many items wait for a person's approval.
	Unapproved int
	// ApproveCommand lists them: the reader's own flags are in it.
	ApproveCommand string
	// Unreadable says a node is there that this release cannot decode.
	Unreadable bool
}

// ReadOrchestrator reads the lease, the health node and the open items of one
// orchestrator. A failed read never hides "down": once the beat is stale the
// line needs nothing else. A node that does not decode (a newer daemon's) is
// left out but counts as existing. With nothing else to show it exists, a
// failed read is an error: absent and unread differ.
func ReadOrchestrator(ctx context.Context, db OrchestratorDB, id string, now time.Time) (OrchestratorSnapshot, error) {
	s := OrchestratorSnapshot{ReadAt: now}
	lease, err := readBeat(ctx, db, id)
	if err != nil {
		return s, err
	}
	s.Beat = lease
	spy := &readSpy{Reader: db}
	if s.Health, s.HasHealth, err = orchestrator.ReadHealth(ctx, spy, id); err != nil {
		s.Health, s.HasHealth = orchestrator.Health{}, false
		switch {
		case spy.err == nil: // it was read, and does not decode
			s.Unreadable = true
		case s.Beat.IsZero() || now.Sub(s.Beat) <= orchestratorStale:
			return s, err
		}
	}
	// A failed listing still leaves the two fixed nodes to read.
	names, failed := orchestrator.PlanNames(ctx, db, id)
	shards := []orchestrator.Shard{orchestrator.ShardState, orchestrator.ShardBacklog}
	for _, name := range names {
		shards = append(shards, orchestrator.PlanShard(name))
	}
	for _, shard := range shards {
		spy.err = nil
		st, err := orchestrator.ReadShard(ctx, spy, id, orchestrator.RoleOrchestrator, shard)
		if err != nil {
			if spy.err != nil {
				failed = spy.err
			} else {
				s.Unreadable = true
			}
			continue
		}
		for _, w := range st.WorkItems {
			if by := w.ApprovedBy(); by != "" {
				if s.ApprovedBy == nil {
					s.ApprovedBy = map[string]string{}
				}
				s.ApprovedBy[w.ID] = by
			}
			if st.NeedsApproval(w) {
				s.Unapproved++
			}
			if !w.Phase.Done() && w.Phase != orchestrator.PhaseFailed {
				s.Open = append(s.Open, w)
			}
		}
	}
	if failed != nil && !s.exists() {
		return s, failed
	}
	return s, nil
}

// readBeat is the lease's last beat. It is read leniently: the daemon that
// writes it may be a release ahead, and watch only shows its age.
func readBeat(ctx context.Context, db orchestrator.Reader, id string) (time.Time, error) {
	path, err := orchestrator.PathLease(id)
	if err != nil {
		return time.Time{}, err
	}
	var lease struct {
		At time.Time `json:"at"`
	}
	_, err = db.Get(ctx, path, &lease)
	return lease.At, err
}

// readSpy keeps the store's own error, which tells a failed read from a node
// that does not decode.
type readSpy struct {
	orchestrator.Reader
	err error
}

func (r *readSpy) Get(ctx context.Context, path string, out any) (bool, error) {
	var raw json.RawMessage
	found, err := r.Reader.Get(ctx, path, &raw)
	if err != nil {
		r.err = err
		return false, err
	}
	if !found {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (s *OrchestratorSnapshot) exists() bool {
	return !s.Beat.IsZero() || s.HasHealth || s.Unreadable || len(s.Open) > 0
}

// OrchestratorLine is the orchestrator as watch shows it. Every string is
// sanitised.
type OrchestratorLine struct {
	State    string
	Detail   string // what the state rests on, one line
	Breakers []OrchestratorBreaker
	Counts   orchestrator.HealthCounts
	Items    []OrchestratorItem
	// Waiting is the held and the overdue items, and those with no next move yet.
	Waiting []OrchestratorWaiting
	// Unapproved is how many items wait for a person's approval.
	Unapproved     int
	ApproveCommand string
	// LastError is the daemon's last error, whatever the state.
	LastError string
}

// OrchestratorBreaker is one breaker that is not closed.
type OrchestratorBreaker struct {
	Dependency, State, Kind, LastError string
	OpenedAt, RetryAt                  time.Time
}

// OrchestratorItem is one item that needs a person or is blocked.
type OrchestratorItem struct {
	ID, Reason, Action string
	Blocked            bool
	By                 string // who approved it, "" when nobody did
}

// OrchestratorWaiting is one item that something holds, or that is past its
// deadline.
type OrchestratorWaiting struct {
	ID, State, HeldBy, Reason string
	Overdue                   bool
	Since                     time.Time
	By                        string // who approved it, "" when nobody did
}

// MergeOrchestrator stamps v with the line of s as of v.Now.
func MergeOrchestrator(v View, project string, s *OrchestratorSnapshot) View {
	v.Orchestrator = orchestratorLine(project, s, v.Now)
	return v
}

// orchestratorLine is nil when there is nothing to say: no read, a stale one,
// or no orchestrator at all (no lease, no health node, no open item).
func orchestratorLine(project string, s *OrchestratorSnapshot, now time.Time) *OrchestratorLine {
	if s == nil || now.Sub(s.ReadAt) > snapshotStale || !s.exists() {
		return nil
	}
	h := s.Health
	l := &OrchestratorLine{State: OrchHealthy, Counts: h.Counts, Unapproved: s.Unapproved, ApproveCommand: s.ApproveCommand, LastError: field(h.LastError)}
	listed := map[string]bool{}
	for _, it := range h.NeedsPerson {
		listed[it.ID] = true
		l.Items = append(l.Items, OrchestratorItem{ID: field(it.ID), Reason: field(it.Reason), Action: field(it.Action), By: field(s.ApprovedBy[it.ID])})
	}
	for _, w := range s.Open {
		if w.Phase == orchestrator.PhaseBlocked && !listed[w.ID] {
			l.Items = append(l.Items, OrchestratorItem{ID: field(w.ID), Reason: field(w.Note), Blocked: true, By: field(s.ApprovedBy[w.ID])})
		}
	}
	for _, w := range h.Waiting {
		if w.HeldBy != "" || w.Overdue || w.State == orchestrator.WaitJudge {
			l.Waiting = append(l.Waiting, OrchestratorWaiting{ID: field(w.Item), State: field(w.State), HeldBy: field(w.HeldBy), Reason: field(w.Reason), Overdue: w.Overdue, Since: w.Since, By: field(s.ApprovedBy[w.Item])})
		}
	}
	deps := make([]string, 0, len(h.Breakers))
	for dep, b := range h.Breakers {
		// "closed" too: a state this release does not know reads as not closed.
		if b.State != string(orchestrator.DepClosed) && b.State != "closed" {
			deps = append(deps, dep)
		}
	}
	slices.Sort(deps)
	var parts []string
	for _, dep := range deps {
		b := h.Breakers[dep]
		ob := OrchestratorBreaker{Dependency: field(dep), State: field(b.State), Kind: field(b.Kind), LastError: field(b.LastError), OpenedAt: b.OpenedAt, RetryAt: b.RetryAt}
		l.Breakers = append(l.Breakers, ob)
		p := ob.Dependency + " breaker " + ob.State
		if !b.OpenedAt.IsZero() {
			p += " " + durText(max(now.Sub(b.OpenedAt), 0))
		}
		p += " (" + project + ")"
		if d := b.RetryAt.Sub(now); d > 0 {
			p += ", retry in " + durText(d)
		}
		if ob.LastError != "" {
			p += ", " + ob.LastError
		}
		parts = append(parts, p)
	}
	switch {
	case s.Beat.IsZero():
		l.State, l.Detail = OrchDown, "no daemon holds the lease"
	case now.Sub(s.Beat) > orchestratorStale:
		l.State, l.Detail = OrchDown, "no heartbeat for "+durText(now.Sub(s.Beat))
	default:
		if h.LastCycle.IsZero() {
			parts = append(parts, "no finished cycle reported")
		} else if d := now.Sub(h.LastCycle); d > orchestratorStale {
			parts = append(parts, "no cycle finished for "+durText(d))
		}
		if len(parts) == 0 {
			l.Detail = fmt.Sprintf("%d active, %d landing, %d needs you", h.Counts.Active, h.Counts.Landing, h.Counts.NeedsPerson)
			break
		}
		if len(deps) == 0 && h.LastError != "" {
			parts = append(parts, field(h.LastError))
		}
		l.State, l.Detail = OrchDegraded, strings.Join(parts, "; ")
	}
	return l
}

// Mine is l without the items somebody other than names approved. The state,
// the counts and what waits for approval stay the project's.
func (l *OrchestratorLine) Mine(names []string) *OrchestratorLine {
	if l == nil || len(names) == 0 {
		return l
	}
	m := *l
	m.Items, m.Waiting = nil, nil
	for _, it := range l.Items {
		if IsMine(names, it.By) {
			m.Items = append(m.Items, it)
		}
	}
	for _, w := range l.Waiting {
		if IsMine(names, w.By) {
			m.Waiting = append(m.Waiting, w)
		}
	}
	return &m
}

func field(s string) string { return clip(oneLine(s)) }

// Key is what of the line makes a new frame: not the ages, which move every
// second.
func (l *OrchestratorLine) Key() string {
	if l == nil {
		return ""
	}
	k := fmt.Sprint(l.State, l.Counts, l.Items, l.waitingLines())
	for _, b := range l.Breakers {
		k += fmt.Sprint(b.Dependency, b.State, b.LastError, b.RetryAt)
	}
	return k
}

// Lines is the line and its items as plain watch prints them.
func (l *OrchestratorLine) Lines(ascii bool) []string {
	out := []string{l.head(ascii)}
	for _, it := range l.Items {
		out = append(out, it.line())
	}
	return append(out, l.waitingLines()...)
}

// waitingLines is a line for each overdue item that asked nobody, and one for
// everything the same thing holds or that waits for approval.
func (l *OrchestratorLine) waitingLines() []string {
	asked := map[string]bool{}
	for _, it := range l.Items {
		asked[it.ID] = true
	}
	var out, holders []string
	held := map[string]int{}
	for _, w := range l.Waiting {
		switch {
		case w.HeldBy != "":
			if held[w.HeldBy]++; held[w.HeldBy] == 1 {
				holders = append(holders, w.HeldBy)
			}
		case !w.Overdue && !asked[w.ID]:
			out = append(out, fmt.Sprintf("  %-9s  %s  %s", "next move", w.ID, w.Reason))
		case !asked[w.ID]:
			out = append(out, fmt.Sprintf("  %-9s  %s  %s: %s", "overdue", w.ID, w.State, w.Reason))
		}
	}
	if l.Unapproved > 0 {
		out = append(out, fmt.Sprintf("  %-9s  %d waiting for approval: %s", "approve", l.Unapproved, l.ApproveCommand))
	}
	for _, by := range holders {
		what := "waiting on " + by
		if who, ok := strings.CutPrefix(by, orchestrator.HeldByApprover); ok {
			what = "for " + runview.LauncherShort(strings.TrimSuffix(who, " starts it")) + "'s orchestrator to start"
		}
		out = append(out, fmt.Sprintf("  %-9s  %d %s", "held", held[by], what))
	}
	return out
}

// head is the line itself.
func (l *OrchestratorLine) head(ascii bool) string {
	mark := map[string]string{OrchHealthy: "●", OrchDegraded: "▲", OrchDown: "✖"}
	if ascii {
		mark = map[string]string{OrchHealthy: "+", OrchDegraded: "!", OrchDown: "x"}
	}
	return fmt.Sprintf("Orchestrator  %s %-8s  %s", mark[l.State], l.State, l.Detail)
}

func (i OrchestratorItem) line() string {
	kind := "needs you"
	if i.Blocked {
		kind = "blocked"
	}
	s := fmt.Sprintf("  %-9s  %s", kind, i.ID)
	if i.Reason != "" {
		s += "  " + i.Reason
	}
	if i.Action != "" {
		s += " -> " + i.Action
	}
	return s
}
