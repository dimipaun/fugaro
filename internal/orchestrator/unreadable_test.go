package orchestrator_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// One repository a cycle cannot read is a skip, and the defect of 2026-12-08
// was the opposite: a project whose repositories do not all live on one forge
// (the sandbox's Bitbucket repository beside its GitHub ones) had one
// repository whose configuration the read path could not read, every cycle
// failed on it, and the breaker paused a daemon whose work was one repository
// away from going on.
//
// What a cycle skips is one repository's items and nothing else: the launcher
// refuses that repository's launch with RepoUnavailable, the cycle records one
// line naming the repository and the cause, serves every other repository's
// items, ends without an error, and does not count toward the streak that asks
// a person. A cycle that could not reach the launcher at all — an identity that
// cannot be minted, a state node that cannot be read — still fails and still
// counts: no repository is read or skipped there, and a person is who fixes it.

// unreadableRepoItem is an approved item in the repository a test names: the
// other half of a cycle that must place work in two repositories and can read
// only one of them.
func unreadableRepoItem(id, repo string, approvedAt time.Time) orchestrator.WorkItem {
	w := workItemOf(id)
	w.Repo = repo
	w.Phase = orchestrator.PhaseQueued
	return o6ApprovedBy(w, approvedAt)
}

// unreadableRefusal is what a launcher refuses one repository's launch with:
// the repository's fugaro.yaml at the ref could not be read, in the few words a
// log line carries.
func unreadableRefusal(repo, why string) error {
	return &orchestrator.RepoUnavailable{Repo: repo, Why: why}
}

// TestOneUnreadableRepositoryIsASkipNotAFailedCycle is the defect itself: a
// cycle over two repositories, one of which the read path refuses, serves the
// other repository's items, ends successfully, and never reaches the streak
// that would pause the daemon.
//
// It is the whole loop and not the classification alone: the cycle runs
// BreakerThreshold+2 times over the same node, because what the trip of
// 2026-12-08 cost was a daemon that could not go on at all — a cycle that
// skipped and then failed on its next turn would trip the breaker one cycle
// later, which is the same outage with one more log line.
//
// Mutation (run, restore): drop the skipUnreadableRepo call from carry's error
// arm — the first cycle ends as the refusal and the second trips the breaker.
func TestOneUnreadableRepositoryIsASkipNotAFailedCycle(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Minute)
	unreadable := unreadableRepoItem("wi-1", "owner/repo", approvedAt)
	readable := unreadableRepoItem("wi-2", "other/place", approvedAt)
	h := newHarness(t, o6Node(t, now, unreadable, readable), now, "20261107-120000-aaaa", "20261107-120000-bbbb")
	h.tick.Breaker = &orchestrator.Breaker{}
	h.launcher.refuseRepos = map[string]error{
		"owner/repo": unreadableRefusal("owner/repo", "no github_app_id recorded for it"),
	}

	// Every cycle is a cycle after ClaimTTL, which is where a lapsed attempt
	// comes back as the re-issue of the run id its intent recorded: the
	// unreadable repository is refused again and the readable one is started
	// again, which is the daemon a person leaves running for a day.
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }

	const cycles = orchestrator.BreakerThreshold + 2
	const readableRunID = "20261107-120000-bbbb"
	var last orchestrator.Report
	for i := 1; i <= cycles; i++ {
		at = now.Add(time.Duration(i) * 2 * orchestrator.ClaimTTL)
		rep, err := h.tick.Step(context.Background())
		if err != nil {
			t.Fatalf("cycle %d ended as %v, and a repository whose configuration could not be read is a skip", i, err)
		}
		if rep.Outcome == orchestrator.CycleFailed {
			t.Fatalf("cycle %d ended %q, and the one repository the read path refuses is not the cycle's failure", i, rep.Outcome)
		}
		if rep.Outcome != orchestrator.CycleProgress {
			t.Fatalf("cycle %d ended %q, and the cycle carried the other repository's item: a project with one unreadable repository is a cycle that still served work", i, rep.Outcome)
		}
		if len(rep.UnreadableRepos) != 1 {
			t.Fatalf("cycle %d reported %d unreadable repositories (%+v), want the one the launcher refused", i, len(rep.UnreadableRepos), rep.UnreadableRepos)
		}
		last = rep
	}

	// The line the daemon logs: the repository, the cause, and nothing of the
	// read's credential. It is bounded because the loop prints it as one line.
	r := last.UnreadableRepos[0]
	if r.Repo != "owner/repo" {
		t.Errorf("the cycle named %q as the skipped repository, want the one the launcher refused (owner/repo)", r.Repo)
	}
	if r.Why == "" {
		t.Error("the skipped repository is reported with no cause, and a person reading the log has nothing to act on")
	}
	if line := r.Repo + " (" + r.Why + ")"; len(line) >= 140 {
		t.Errorf("the skip line is %d characters, and the daemon's log keeps one short line: %q", len(line), line)
	}

	// The other repository is served every cycle, and the refused one is asked
	// about every cycle and started none of them.
	var askedReadable int
	for _, spec := range h.launcher.specs {
		if spec.Repo != "owner/repo" && spec.Repo != "other/place" {
			t.Fatalf("the cycles launched a spec for the repository %q, and the node names two", spec.Repo)
		}
		if spec.ItemID == "wi-2" {
			askedReadable++
		}
	}
	if askedReadable != cycles {
		t.Errorf("the readable repository's item was asked about %d times over %d cycles, and every cycle serves it", askedReadable, cycles)
	}
	started := h.launcher.started
	if len(started) != cycles {
		t.Fatalf("the cycles started %v, want the readable repository's run once per cycle", started)
	}
	for _, id := range started {
		if id != readableRunID {
			t.Fatalf("the cycles started the run %q, and the only run ever started is the readable repository's own (%s): the refused repository's attempt must start nothing", id, readableRunID)
		}
	}
	if st := h.state(); len(st.WorkItems) != 2 {
		t.Fatalf("the node carries %d items after the cycles: %+v", len(st.WorkItems), st.WorkItems)
	}
	if st := h.state(); len(st.Decisions) != 0 {
		t.Errorf("the breaker asked a person a question over one unreadable repository: %+v", st.Decisions)
	}
}

// TestAProjectWhoseEveryRepositoryIsUnreadableStillAsksAPerson is the other
// edge of the skip, and the one the skip of 2026-12-08 must not lose: a read
// that fails for EVERY repository of the project is the whole project's fact —
// the forge is down, the credentials service serves no Bitbucket read, every
// repository the node names lives on one — and the daemon must reach the
// breaker's question rather than loop for a day saying it is in flight.
//
// What separates the two is what the cycle is left with. One unreadable
// repository beside a readable one is a cycle that still carried work; the item
// it could not read is one item's turn. Every repository unreadable is a cycle
// that started nothing, folded nothing and read nothing, and the attempt each
// refused launch committed is not work going anywhere: it is the same refusal
// recorded, which is why the open intent it leaves must not read as in-flight
// either.
//
// Mutation (run, restore): let the unreadable skip answer CycleInFlight with no
// other work in the cycle — the run below ends after BreakerThreshold+3 cycles
// with no question asked, which is the outage with the log line.
func TestAProjectWhoseEveryRepositoryIsUnreadableStillAsksAPerson(t *testing.T) {
	now := o6Now()
	item := unreadableRepoItem("wi-1", "owner/repo", now.Add(-time.Minute))
	h := newHarness(t, o6Node(t, now, item), now, "20261107-120000-aaaa", "20261107-120000-bbbb")
	h.tick.Breaker = &orchestrator.Breaker{}
	h.launcher.refuseRepos = map[string]error{
		"owner/repo": unreadableRefusal("owner/repo", "no github_app_id recorded for it"),
	}
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }

	for i := 1; i <= orchestrator.BreakerThreshold+3; i++ {
		at = now.Add(time.Duration(i) * 2 * orchestrator.ClaimTTL)
		rep, err := h.tick.Step(context.Background())
		if err != nil {
			t.Fatalf("cycle %d ended as %v, and the read path's refusal is the cycle's to skip", i, err)
		}
		if rep.Outcome == orchestrator.CycleProgress {
			t.Fatalf("cycle %d ended %q, and the cycle carried no work: every repository the node names was unreadable", i, rep.Outcome)
		}
		// Up to the threshold the cycles are the streak the breaker counts, and
		// an in-flight reading is the one that would never reach it: nothing is
		// going, and the only intent the state carries is the refused launch's
		// own. Past it the question stands and the daemon is paused on it, which
		// is the reading a breaker-open cycle has always had.
		if i <= orchestrator.BreakerThreshold && rep.Outcome == orchestrator.CycleInFlight {
			t.Fatalf("cycle %d ended %q, and nothing was going: the only intent the cycle left is the refused launch's own", i, rep.Outcome)
		}
	}
	got := h.state()
	if len(got.Decisions) != 1 {
		t.Fatalf("the node carries %d questions after %d cycles that achieved nothing, want the breaker's one", len(got.Decisions), orchestrator.BreakerThreshold+3)
	}
	d := got.Decisions[0]
	if !strings.HasPrefix(d.ID, orchestrator.BreakerDecisionID+"-") || d.WaitingOn != orchestrator.OnPerson {
		t.Errorf("the cycles that read no repository left %+v, and what they ask is a person's question", d)
	}
}

// TestTheWholeCycleFailuresStillTripTheBreaker is the other edge of the same
// rule: a cycle that could not reach the launcher at all is a cycle nobody
// skipped out of, and it fails and counts exactly as it did before there was a
// skip — so the guard that asks a person when the daemon has achieved nothing
// for three cycles is unchanged.
//
// It is one launch and not a project's worth of them: the launcher refuses for
// a reason that is no repository's (a run it would not start), and what the
// cycle does with it is the daemon's own failure.
//
// Mutation (run, restore): mark every Launch refusal as RepoUnavailable — a
// launcher that cannot start anything is a daemon that never asks for help,
// and the three cycles below end without an error.
func TestTheWholeCycleFailuresStillTripTheBreaker(t *testing.T) {
	now := o6Now()
	item := unreadableRepoItem("wi-1", "owner/repo", now.Add(-time.Minute))
	h := newHarness(t, o6Node(t, now, item), now, "20261107-120000-aaaa")
	h.tick.Breaker = &orchestrator.Breaker{}
	h.launcher.refuse = errors.New("the launcher would not start it")
	// Past ClaimTTL on every cycle but the first, so the attempt the failed
	// launch left behind comes back as a launch this cycle makes again: three
	// cycles that each tried and did not get there, which is the streak.
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }

	for i := 1; i <= orchestrator.BreakerThreshold; i++ {
		at = now.Add(time.Duration(i) * 2 * orchestrator.ClaimTTL)
		rep, err := h.tick.Step(context.Background())
		if err == nil {
			t.Fatalf("cycle %d ended without an error, and a launch the launcher would not make is the daemon's own failure", i)
		}
		if rep.Outcome != orchestrator.CycleFailed {
			t.Fatalf("cycle %d ended %q, and a cycle that did not finish failed", i, rep.Outcome)
		}
		if len(rep.UnreadableRepos) != 0 {
			t.Fatalf("cycle %d reported %+v as an unreadable repository, and no repository was read", i, rep.UnreadableRepos)
		}
	}
	got := h.state()
	if len(got.Decisions) != 1 {
		t.Fatalf("the node carries %d questions after %d failed cycles, want the breaker's one", len(got.Decisions), orchestrator.BreakerThreshold)
	}
	d := got.Decisions[0]
	if !strings.HasPrefix(d.ID, orchestrator.BreakerDecisionID+"-") || d.WaitingOn != orchestrator.OnPerson {
		t.Errorf("the failed cycles left %+v, and what the streak asks is a person's question", d)
	}
}
