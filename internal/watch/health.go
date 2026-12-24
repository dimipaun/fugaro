package watch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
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
}

// ReadOrchestrator reads the lease, the health node and the open items of one
// orchestrator. Item nodes this release cannot read are left out rather than
// hiding the line: a newer daemon may write them.
func ReadOrchestrator(ctx context.Context, db OrchestratorDB, id string, now time.Time) (OrchestratorSnapshot, error) {
	s := OrchestratorSnapshot{ReadAt: now}
	lease, err := orchestrator.ReadLeaseNode(ctx, db, id)
	if err != nil {
		return s, err
	}
	s.Beat = lease.At
	if s.Health, s.HasHealth, err = orchestrator.ReadHealth(ctx, db, id); err != nil {
		return s, err
	}
	shards, err := orchestrator.ReadShards(ctx, db, id, orchestrator.RoleOrchestrator)
	if err != nil {
		return s, nil
	}
	for _, st := range shards {
		for _, w := range st.WorkItems {
			if !w.Phase.Done() && w.Phase != orchestrator.PhaseFailed {
				s.Open = append(s.Open, w)
			}
		}
	}
	return s, nil
}

// OrchestratorLine is the orchestrator as watch shows it. Every string is
// sanitised.
type OrchestratorLine struct {
	State    string
	Detail   string // what the state rests on, one line
	Breakers []OrchestratorBreaker
	Counts   orchestrator.HealthCounts
	Items    []OrchestratorItem
}

// OrchestratorBreaker is one breaker that is not closed.
type OrchestratorBreaker struct {
	Dependency, State, LastError string
	OpenedAt, RetryAt            time.Time
}

// OrchestratorItem is one item that needs a person or is blocked.
type OrchestratorItem struct {
	ID, Reason, Action string
	Blocked            bool
}

// MergeOrchestrator stamps v with the line of s as of v.Now.
func MergeOrchestrator(v View, project string, s *OrchestratorSnapshot) View {
	v.Orchestrator = orchestratorLine(project, s, v.Now)
	return v
}

// orchestratorLine is nil when there is nothing to say: no read, a stale one,
// or no orchestrator at all (no lease, no health node, no open item).
func orchestratorLine(project string, s *OrchestratorSnapshot, now time.Time) *OrchestratorLine {
	if s == nil || now.Sub(s.ReadAt) > snapshotStale || (s.Beat.IsZero() && !s.HasHealth && len(s.Open) == 0) {
		return nil
	}
	h := s.Health
	l := &OrchestratorLine{State: OrchHealthy, Counts: h.Counts}
	listed := map[string]bool{}
	for _, it := range h.NeedsPerson {
		listed[it.ID] = true
		l.Items = append(l.Items, OrchestratorItem{ID: field(it.ID), Reason: field(it.Reason), Action: field(it.Action)})
	}
	for _, w := range s.Open {
		if w.Phase == orchestrator.PhaseBlocked && !listed[w.ID] {
			l.Items = append(l.Items, OrchestratorItem{ID: field(w.ID), Reason: field(w.Note), Blocked: true})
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
		ob := OrchestratorBreaker{Dependency: field(dep), State: field(b.State), LastError: field(b.LastError), OpenedAt: b.OpenedAt, RetryAt: b.RetryAt}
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

func field(s string) string { return clip(oneLine(s)) }

// Key is what of the line makes a new frame: not the ages, which move every
// second.
func (l *OrchestratorLine) Key() string {
	if l == nil {
		return ""
	}
	k := fmt.Sprint(l.State, l.Counts, l.Items)
	for _, b := range l.Breakers {
		k += fmt.Sprint(b.Dependency, b.State, b.LastError, b.RetryAt)
	}
	return k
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
