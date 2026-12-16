package cli

//fugaro:labels runs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestActiveListingCallBudget pins the call budget the late-November fix
// bought (D3540, D3543): an active listing costs the runs that can still be
// going and never the history the bucket retains.
//
// The fixture puts 40 executions that are still going in front of N terminal
// ones a month old, the fake pages a hundred executions at a time and honours
// no Since (Cloud Run's list API has no such filter, F25), and every listing
// the client made is what shows the bound: the client stops at the first
// execution older than it. For `runs ls --state running` the bound is
// backend.ActiveSince; for plain `runs ls` it is the executionsSince floor of
// the listed page, taken from the newest runs' own mint times. Either way the
// count is the same at N = 100 and N = 10,000, and no execution is read back
// one by one.
//
// The third row is the control, and it is what makes this a check: the same
// listing with its bound replaced by zero pages through every retained
// execution, so its count at N = 10,000 sits far above its count at N = 100.
// A row whose bound went missing would read exactly like that row, which is
// why it stays beside the two bounded ones (D3543, the red step).
func TestActiveListingCallBudget(t *testing.T) {
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	lsNow = func() time.Time { return at }

	const (
		active      = 40
		historyFew  = 100
		historyMany = 10_000
	)
	// ceil(active/100) + 1: one page holds everything inside the bound, and the
	// listing stops on the first execution older than it.
	const wantAtMost = (active+99)/100 + 1

	// measure lists once against a fresh fixture -- active executions that are
	// still going, and n terminal ones older than any bound -- and returns the
	// executions listings, the executions.get reads the fake answered, and the
	// rows the listing printed (-1 for the raw backend row, which prints
	// nothing).
	measure := func(t *testing.T, args []string, unbound bool, n int) (lists, gets, rows int) {
		t.Helper()
		f := newCloudFixture(t)
		seedExecutionHistory(t, f, active, n, at)
		if unbound {
			// The bound replaced by zero: the same wildcard listing with no
			// floor at all, which is the path the fix bounded.
			env, err := openCloud(context.Background(), cloudOptions{stderr: discard})
			if err != nil {
				t.Fatal(err)
			}
			defer env.Close()
			if _, err := env.be.List(context.Background(), backend.ListFilter{}); err != nil {
				t.Fatalf("unbounded list: %v", err)
			}
			l, g := executionsCalls(f.run.Requests())
			return l, g, -1
		}
		got, errOut, err := execute(t, append([]string{"runs", "ls", "--json"}, args...)...)
		if err != nil {
			t.Fatalf("runs ls %v: %v (%s)", args, err, errOut)
		}
		var doc lsOut
		if err := json.Unmarshal([]byte(got), &doc); err != nil {
			t.Fatalf("decoding runs ls %v: %v: %s", args, err, got)
		}
		l, g := executionsCalls(f.run.Requests())
		return l, g, len(doc.Runs)
	}

	cases := []struct {
		name    string
		args    []string
		unbound bool
	}{
		{name: "runs ls --state running", args: []string{"--state", "running"}},
		{name: "runs ls"},
		{name: "the bound replaced by zero", unbound: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			few, fewGets, fewRows := measure(t, c.args, c.unbound, historyFew)
			many, manyGets, manyRows := measure(t, c.args, c.unbound, historyMany)
			if c.unbound {
				if many <= few {
					t.Errorf("the unbounded listing made %d calls at %d terminal executions and %d at %d, want the count to grow: the control only proves the two bounded rows can fail if it is sensitive to history",
						many, historyMany, few, historyFew)
				}
				return
			}
			// The listing really read the executions: every active run is a
			// row, so a listing that skipped the read cannot pass the budget by
			// making no call at all.
			if fewRows != active || manyRows != active {
				t.Errorf("the listing printed %d and %d runs, want the %d that are still going", fewRows, manyRows, active)
			}
			if few < 1 {
				t.Errorf("the listing made %d executions listings, want at least the one it joins from", few)
			}
			if few != many {
				t.Errorf("%d executions listings at %d terminal executions, %d at %d: an active listing costs the runs that can still be going, never the history retained (D3540, D3543)",
					few, historyFew, many, historyMany)
			}
			if many > wantAtMost {
				t.Errorf("%d executions listings at %d terminal executions, want at most %d (ceil(%d/100)+1)",
					many, historyMany, wantAtMost, active)
			}
			if g := fewGets + manyGets; g != 0 {
				t.Errorf("%d executions.get calls, want none: the runs are joined from the listing's own executions, never read back one at a time", g)
			}
		})
	}
}

// seedExecutionHistory gives f the history the budget is measured against:
// terminal executions a month old, then the executions that are still going,
// each with the run a listing joins it to. The old ones are created first so
// the fake's newest-first order puts the live ones on the first page, as a
// real Cloud Run listing of a busy project would.
func seedExecutionHistory(t *testing.T, f *cloudFixture, active, terminal int, at time.Time) {
	t.Helper()
	job := testutil.JobNamed(appSlug, "web")
	old := at.Add(-30 * 24 * time.Hour)
	for i := 0; i < terminal; i++ {
		x := f.run.Start(job)
		f.run.SetCreated(x, old.Add(-time.Duration(i)*time.Minute))
		f.run.SetState(x, backend.StateSucceeded)
	}
	for i := 0; i < active; i++ {
		id := recentRunID(t, time.Duration(i+1)*time.Second, fmt.Sprintf("%04x", i))
		exec := seedLiveRun(t, f, id, &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
			Status: runstore.StatusRunning, Stage: "implement"}, nil)
		f.run.SetState(exec, backend.StateRunning)
		f.run.SetCreated(exec, at.Add(-time.Duration(i+1)*time.Second))
	}
}

// executionsCalls counts the executions listings and executions.get reads in
// reqs: a wildcard listing ends at "/executions", a one-run read has a name
// after it.
func executionsCalls(reqs []gcpfake.Request) (lists, gets int) {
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
