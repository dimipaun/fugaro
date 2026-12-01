package budget_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// TestSweepCallBudget is the sweeper's half of D3543: one pass costs the runs
// that can still be live and never the history the database retains.
//
// The fixture puts 40 executions that are still running in front of N terminal
// ones a month old. The fake pages a hundred executions at a time and honours
// no Since (Cloud Run's list API has no such filter, F25), so the executions
// listings the client made are what shows the bound: the client stops at the
// first execution older than it. The sweep's bound is backend.ActiveSince
// (D3540), and the count is the same at N = 100 and N = 10,000.
//
// The zero row is the control and is what makes this a check: the same listing
// with its bound replaced by zero pages through every retained execution, so
// its count at N = 10,000 sits far above its count at N = 100. A bound that
// went missing would read exactly like that row.
func TestSweepCallBudget(t *testing.T) {
	const (
		active      = 40
		historyFew  = 100
		historyMany = 10_000
	)
	// ceil(active/100) + 1: one page holds everything inside the bound, and the
	// listing stops on the first execution older than it.
	const wantAtMost = (active+99)/100 + 1

	// measure sweeps once against a fresh fixture -- active executions that are
	// still running, and n terminal ones older than any bound -- and returns
	// the executions listings and executions.get reads the fake answered.
	measure := func(t *testing.T, unbound bool, n int) (lists, gets int) {
		t.Helper()
		e := newSweepEnv(t)
		if !unbound {
			be, ok := e.sw.Execs.(backend.Backend)
			if !ok {
				t.Fatalf("the sweep's Execs is %T, not a backend to bound by", e.sw.Execs)
			}
			e.sw.Since = backend.ActiveSince(context.Background(), be, backend.CloudRun, sweepNow, nil)
		}
		seedSweepHistory(e, active, n)
		e.sweep()
		return sweepExecutionCalls(e.run.Requests())
	}

	cases := []struct {
		name    string
		unbound bool
	}{
		{name: "the sweep's own bound"},
		{name: "the bound replaced by zero", unbound: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			few, fewGets := measure(t, c.unbound, historyFew)
			many, manyGets := measure(t, c.unbound, historyMany)
			if c.unbound {
				if many <= few {
					t.Errorf("the unbounded sweep made %d calls at %d terminal executions and %d at %d, want the count to grow: the control only proves the bounded row can fail if it is sensitive to history",
						many, historyMany, few, historyFew)
				}
				return
			}
			if few < 1 {
				t.Errorf("the sweep made %d executions listings, want at least the one it joins the registry against", few)
			}
			if few != many {
				t.Errorf("%d executions listings at %d terminal executions, %d at %d: the sweep costs the runs that can still be live, never the history retained (D3540, D3543)",
					few, historyFew, many, historyMany)
			}
			if many > wantAtMost {
				t.Errorf("%d executions listings at %d terminal executions, want at most %d (ceil(%d/100)+1)",
					many, historyMany, wantAtMost, active)
			}
			if g := fewGets + manyGets; g != 0 {
				t.Errorf("%d executions.get calls, want none: a sweep reads the one wildcard listing and no execution one at a time", g)
			}
		})
	}
}

// seedSweepHistory gives e the history the budget is measured against:
// terminal executions a month old, then executions that are still running,
// created last so the fake's newest-first order puts the live ones on the
// first page, as a real Cloud Run listing of a busy project would.
func seedSweepHistory(e *sweepEnv, active, terminal int) {
	e.t.Helper()
	old := sweepNow.Add(-30 * 24 * time.Hour)
	for i := 0; i < terminal; i++ {
		x := e.run.Start(e.jobID)
		e.run.SetCreated(x, old.Add(-time.Duration(i)*time.Minute))
		e.run.SetState(x, backend.StateSucceeded)
	}
	for i := 0; i < active; i++ {
		x := e.run.Start(e.jobID)
		e.run.SetCreated(x, sweepNow.Add(-time.Duration(i+1)*time.Second))
		e.run.SetState(x, backend.StateRunning)
	}
}

// sweepExecutionCalls counts the executions listings and executions.get reads
// in reqs: a wildcard listing ends at "/executions", a one-run read has a name
// after it.
func sweepExecutionCalls(reqs []gcpfake.Request) (lists, gets int) {
	for _, r := range reqs {
		if r.Method != http.MethodGet {
			continue
		}
		switch {
		case strings.HasSuffix(r.Path, "/executions"):
			lists++
		case strings.Contains(r.Path, "/executions/"):
			gets++
		}
	}
	return lists, gets
}
