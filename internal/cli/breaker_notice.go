package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
)

// The one line an open breaker question prints on doctor and on `fugaro runs
// ls`: which decision it is, how long it has stood, and what ends it. No
// question has to be answered to restart work: a workspace's pause lifts itself
// and an earlier release's question is the daemon's to close. Both surfaces
// build it from these so they cannot drift, and
// it is the sentence a session reads in the brief's own words
// (internal/orchestrator's BreakerBriefPrefix).
//
// The question's id is in the line because an answer names it, and
// `fugaro orchestrator answer <id>` reads the revision itself, so the line is
// one the owner runs as printed. A hostile writer is not what the answer
// loosens — the daemon-only gate is on WRITING a breaker-tripped-* decision,
// not on resolving one, and a session resolving it is the person's own
// credential acting for them.
func breakerHolds(id, age string) string {
	if orchestrator.RetiredQuestion(id) {
		return id + " is left from an old release (" + age + ")"
	}
	return id + " holds the daemon (" + age + ")"
}

func breakerFix(id string) string {
	answer := "`fugaro orchestrator answer " + id + "`"
	switch {
	case orchestrator.RetiredQuestion(id):
		return "nothing to answer; a restarted daemon closes it"
	case strings.HasPrefix(id, orchestrator.WorkspaceDecisionID+"-"):
		return "lifts itself; sooner: " + answer
	}
	return "answer it: " + answer
}

// breakerNotice is breakerHolds and breakerFix as the one line runs ls prints:
// the same sentence doctor's item is made of.
func breakerNotice(id, age string) string { return breakerHolds(id, age) + " " + breakerFix(id) }

// doctorOrchestratorBreaker is doctor's line about a breaker question nobody
// has answered: the pause that holds the resume pass and every launch, which
// otherwise prints nothing anywhere and is found only by reading the node.
//
// It reads the state the way `fugaro orchestrator state` does, and it is
// offline-safe in the sense doctor's checks are: a project with no Firebase
// backend has no node to read and is silence (the same silence
// doctorPolicyChecks keeps), and a backend that cannot be reached is an info
// line carrying the unread marker rather than a pass — an unknown is not
// "fine". The line itself is a finding once the question is older than an hour
// and info under it, so a fresh trip is shown without failing `--strict`, and
// the class is actionable either way (doctorActionableInfoIDs): the one thing
// to do about it is a command, and hiding it would hide the work.
func doctorOrchestratorBreaker(ctx context.Context, lc *localcfg.Config) []doctorCheck {
	const id = "orchestrator-breaker"
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: fmt.Sprintf("whether a breaker question is holding the orchestrator could not be checked: %v", err),
			Fix:     "log in with the credentials doctor uses to reach the budget database, then run doctor again"}}
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: fmt.Sprintf("whether a breaker question is holding the orchestrator could not be checked: the budget database is not project %s's own (%v)", lc.Name, err),
			Fix:     "fix budget.rtdb_url in the project's config, then run doctor again"}}
	}
	var s orchestrator.State
	own, err := orchestratorID(ctx, lc)
	if err == nil {
		s, err = orchestrator.ReadState(ctx, db, own, orchestrator.RoleOrchestrator)
	}
	if err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: fmt.Sprintf("the orchestrator's state could not be read, so whether a breaker question is holding it is unknown: %v", err),
			Fix:     "check that the credentials doctor uses can read the budget database, then run doctor again"}}
	}
	now := budgetNow()
	d, ok := orchestrator.OpenBreaker(s, now)
	if !ok {
		return nil
	}
	age := orchestrator.BreakerAgeWords(now, d.At)
	severity := "info"
	if now.Sub(d.At) >= time.Hour {
		severity = "warning"
	}
	return []doctorCheck{{ID: id, Severity: severity, Problem: breakerHolds(d.ID, age), Fix: breakerFix(d.ID)}}
}

// lsStalled reports whether a listing shows work an open breaker could be
// holding back: a paused run, or a run older than an hour. It reads the rows
// the listing has already read and nothing else — the trigger for the one line
// runs ls prints, never a second read.
func lsStalled(rows []runview.Row, now time.Time) bool {
	for _, r := range rows {
		if r.Status == string(runstore.StatusPaused) || now.Sub(r.Created) > time.Hour {
			return true
		}
	}
	return false
}

// lsBreakerNotice reads this machine's cached brief for the project's own
// orchestrator — the same local file the orchestrator skill's session-start
// print reads, never the node — and returns the one line to print when an
// unanswered breaker question is holding it, and "" when there is none to
// print. It is the only read runs ls makes for this: the listing already
// reaches no orchestrator node and this adds none, so a machine with no cache
// skips the line rather than reporting a file it does not have.
//
// The line is the pause, so it cannot outlive it: a workspace's question
// past WorkspacePauseWindow has lifted itself, and the cached brief the daemon
// wrote before that still carries it — a daemon that has since stopped would
// otherwise have runs ls print a pause nobody is under, with an age that grows
// for good. That is the same skip OpenBreaker makes.
//
// cause names why no line could be read, for the caller that prints it in
// --json's notes: a stalled listing whose breaker check skipped is a fact a
// reader of the document can tell apart from a listing with no breaker.
func lsBreakerNotice(id string, now time.Time) (line, cause string) {
	c, _, err := readOrchestratorBriefCache(os.Getenv, id)
	if err != nil {
		return "", oneLine(err.Error())
	}
	question, at, ok := orchestrator.ParseBreakerBrief(c.Brief)
	if !ok {
		return "", ""
	}
	if strings.HasPrefix(question, orchestrator.WorkspaceDecisionID+"-") && !now.Before(at.Add(orchestrator.WorkspacePauseWindow)) {
		return "", ""
	}
	return breakerNotice(question, orchestrator.BreakerAgeWords(now, at)), ""
}
