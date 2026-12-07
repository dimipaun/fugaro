package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
)

// The one line an open breaker prints on doctor and on `fugaro runs ls`: its
// age and the one command that answers it. Both surfaces build it from this
// pair so they cannot drift, and it is the sentence a session reads in the
// brief's own words (internal/orchestrator's BreakerBriefPrefix).
//
// The command is `fugaro orchestrator patch`: the one door a session writes
// through, with the decision_resolve op the state model accepts from a session
// (patch.go). A hostile writer is not what the answer loosens — the daemon-only
// gate is on WRITING a breaker-tripped-* decision, not on resolving one, and a
// session resolving it is the person's own credential acting for them.
func breakerProblem(age string) string {
	return "the orchestrator is held by an unanswered breaker decision (" + age + ")"
}

const breakerFix = "answer it: `fugaro orchestrator patch`"

// breakerNotice is breakerProblem and breakerFix as the one line runs ls
// prints: the same sentence doctor's item is made of.
func breakerNotice(age string) string {
	return breakerProblem(age) + ": " + breakerFix
}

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
	s, err := orchestrator.ReadState(ctx, db, lc.Name, orchestrator.RoleOrchestrator)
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
	return []doctorCheck{{ID: id, Severity: severity, Problem: breakerProblem(age), Fix: breakerFix}}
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
// unanswered breaker question is holding it. It is the only read runs ls makes
// for this: the listing already reaches no orchestrator node, and this adds
// none, so a machine with no cache answers with the cause and the caller skips
// the line in silence.
func lsBreakerNotice(project string, now time.Time) (line, cause string) {
	c, _, err := readOrchestratorBriefCache(os.Getenv, project)
	if err != nil {
		return "", oneLine(err.Error())
	}
	_, at, ok := orchestrator.ParseBreakerBrief(c.Brief)
	if !ok {
		return "", ""
	}
	return breakerNotice(orchestrator.BreakerAgeWords(now, at)), ""
}
