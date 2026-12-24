package orchestrator_test

import (
	"context"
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
// items, and ends without an error. A cycle that could not reach the launcher at all — an
// identity that cannot be minted, a state node that cannot be read — still
// fails: no repository is read or skipped there.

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
// other repository's items and ends successfully.
//
// It is the whole loop and not the classification alone: the cycle runs
// several times over the same node, because a cycle that skipped and then
// failed on its next turn would be the same outage one cycle later.
//
// Mutation (run, restore): drop the skipUnreadableRepo call from carry's error
// arm — the first cycle ends as the refusal.
func TestOneUnreadableRepositoryIsASkipNotAFailedCycle(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Minute)
	unreadable := unreadableRepoItem("wi-1", "owner/repo", approvedAt)
	readable := unreadableRepoItem("wi-2", "other/place", approvedAt)
	h := newHarness(t, o6Node(t, now, unreadable, readable), now, "20261107-120000-aaaa", "20261107-120000-bbbb")
	h.launcher.refuseRepos = map[string]error{
		"owner/repo": unreadableRefusal("owner/repo", "no github_app_id recorded for it"),
	}

	// Every cycle is a cycle after ClaimTTL, which is where a lapsed attempt
	// comes back as the re-issue of the run id its intent recorded: the
	// unreadable repository is refused again and the readable one is started
	// again, which is the daemon a person leaves running for a day.
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }

	const cycles = 5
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

// TestAProjectWhoseEveryRepositoryIsUnreadableIsNotInFlight is the other edge
// of the skip: when every repository is unreadable nothing is going, and the
// intent a refused launch committed must not read as in flight.
func TestAProjectWhoseEveryRepositoryIsUnreadableIsNotInFlight(t *testing.T) {
	now := o6Now()
	item := unreadableRepoItem("wi-1", "owner/repo", now.Add(-time.Minute))
	h := newHarness(t, o6Node(t, now, item), now, "20261107-120000-aaaa", "20261107-120000-bbbb")
	h.launcher.refuseRepos = map[string]error{
		"owner/repo": unreadableRefusal("owner/repo", "no github_app_id recorded for it"),
	}
	at := now
	h.tick.Now = func() (time.Time, bool) { return at, true }

	for i := 1; i <= 3; i++ {
		at = now.Add(time.Duration(i) * 2 * orchestrator.ClaimTTL)
		rep, err := h.tick.Step(context.Background())
		if err != nil {
			t.Fatalf("cycle %d ended as %v, and the read path's refusal is the cycle's to skip", i, err)
		}
		if rep.Outcome == orchestrator.CycleProgress || rep.Outcome == orchestrator.CycleInFlight {
			t.Fatalf("cycle %d ended %q, and every repository the node names was unreadable", i, rep.Outcome)
		}
	}
}
