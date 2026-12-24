package orchestrator

import (
	"fmt"
	"strings"
	"time"
)

// WorkspacePauseWindow is how long a pause a workspace's refusal raised holds
// the daemon before it lifts itself (O19, D2022 (a)).
//
// It is the bound the pause owes the marker it is raised from. The marker is
// written into the run's own record, which the run's own job account writes,
// and a run is the untrusted party here: a hostile run reaches that account's
// token from the metadata server and can write a workspace's refusal into its
// own record with no workspace's service involved at all (SECURITY.md, "Runs
// of one repository can see each other"). Corroborating the marker against the
// halt beside it (ee/orchestrator.WorkspaceRefused) costs a forger the shape of
// a refusal and not the pause, because the forger writes the halt too — so the
// pause is bounded in time instead: an hour of queue at most, once, and a
// person who answers sooner ends it. A person who wants the queue stopped
// longer stops it the way the other stops work, with the kill switch.
//
// It is read and not written: nothing retires the question, so a person may
// still answer it after the window has passed (the answer then changes
// nothing), and the record keeps what the daemon asked and when.
const WorkspacePauseWindow = time.Hour

// WorkspaceDecisionID is what the question a workspace's refusal raises is
// recognised by, between the pause's prefix and the question's own stamp. It
// stays under BreakerDecisionID's prefix, which is what keeps the pause the one
// Plan already refuses over and the write the daemon's own (patch.go's
// applyDecisionAdd refuses the prefix from every other class) — and what tells
// this question from an earlier release's (RetiredQuestion).
const WorkspaceDecisionID = BreakerDecisionID + "-workspace"

// refusalTransition is the audit line a run a workspace refused leaves, under
// the run's own id: the daemon's record of which run the workspace stopped,
// beside the question it raised about it. It is derived from the run and this
// name (EntryID), so a cycle that sees the same refusal again writes the key it
// wrote before rather than a second line.
const refusalTransition = "workspace-refused"

// BreakerDecisionID is the id prefix of a question that pauses the daemon, and
// what a caller recognises the pause by.
//
// A read of the state cannot tell who wrote what it reads, so the class is
// settled at the write: applyDecisionAdd refuses this prefix from every class
// but the daemon. Without that gate any writer able to add a decision, a session
// or a decision agent included, would stop every spawn on the node until a
// person resolved it.
const BreakerDecisionID = "breaker-tripped"

// CycleOutcome is how one cycle ended: the tick's own summary of itself and not
// a run's status. Nothing counts it.
type CycleOutcome string

const (
	// CycleProgress is a cycle that moved something: a run started, an item
	// folded, a decision resolved.
	CycleProgress CycleOutcome = "progress"
	// CycleFailed is a cycle that tried and did not get there: a start the
	// platform refused, a report it could not read.
	CycleFailed CycleOutcome = "failed"
	// CycleEmpty is a cycle with work the daemon could act on and nothing done.
	CycleEmpty CycleOutcome = "empty"
	// CycleIdle is a cycle with no work the daemon could act on: nothing
	// approved to start, nothing running, nothing in review.
	CycleIdle CycleOutcome = "idle"
	// CycleInFlight is a cycle whose only news is work still going: a run this
	// daemon started that has not reported, a wait a hook retried, an item
	// another orchestrator of the project holds the claim on (Skipped), or a
	// call a dependency's breaker holds (Held).
	CycleInFlight CycleOutcome = "in-flight"
)

// RetiredQuestion reports whether id is the question an earlier release raised
// after three empty or failed cycles. No release raises it now, and the daemon closes an open one
// (D4971), so an upgrade needs no answer from a person. Only that release's
// stamp shape matches: any other id under the prefix is not this one's to close.
func RetiredQuestion(id string) bool {
	stamp, ok := strings.CutPrefix(id, BreakerDecisionID+"-")
	_, err := time.Parse("20060102T150405Z", stamp)
	return ok && err == nil
}

// retiredAnswer is the note the daemon closes it with.
const retiredAnswer = "Closed by the daemon: empty or failed cycles no longer stop work."

// BreakerOpen reports whether the node carries an unanswered question that
// pauses the daemon at now. It is read off the state, so a daemon that has just
// started keeps the pause until the question is answered.
//
// now is the server's clock and not this process's (D1230), and it is here
// because a workspace's pause lifts itself once WorkspacePauseWindow has passed
// (O19).
func BreakerOpen(s State, now time.Time) bool {
	_, ok := OpenBreaker(s, now)
	return ok
}

// OpenBreaker returns the unanswered breaker question standing on the node at
// now, and false when
// none stands. It is BreakerOpen's own read, kept whole so that the three
// surfaces that have to say *which* question holds the daemon (the state brief,
// `fugaro doctor` and `fugaro runs ls`) read the same decision the pause is
// read from rather than a second reading that could drift.
//
// The answer to "is there one" is BreakerOpen, and this is how the caller that
// wants the question itself gets it: a question past its workspace window is
// not the pause, so it is skipped exactly as BreakerOpen skips it.
func OpenBreaker(s State, now time.Time) (Decision, bool) {
	for _, d := range s.Decisions {
		if d.Resolved() || !strings.HasPrefix(d.ID, BreakerDecisionID+"-") {
			continue
		}
		if strings.HasPrefix(d.ID, WorkspaceDecisionID+"-") && !now.Before(d.At.Add(WorkspacePauseWindow)) {
			continue
		}
		return d, true
	}
	return Decision{}, false
}

// BreakerAgeWords is how long ago the question was asked, in words a one-line
// message can carry: whole days beyond a day, whole hours beyond an hour, whole
// minutes beyond a minute, and seconds under one. A question stamped in the
// future — a clock skew between the server that stamped it and the reader — is
// "0s" rather than a negative age.
func BreakerAgeWords(now, at time.Time) string {
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	switch {
	case d >= 24*time.Hour:
		days := int(d / (24 * time.Hour))
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

// dropLapsedWorkspaceQuestions is s without the workspace questions whose
// window has passed and that nobody answered: the questions BreakerOpen no
// longer reads as the pause.
//
// Nothing else retires one. Retention never drops an open decision — Retain's
// own rules and shrink's both stop at it, and Retain has no caller in the loop
// at all — so a question left here is a decision the document carries for good,
// and the pause lifts on its own: a refusal an hour raises a question an hour,
// ~24 a day, and the node is at MaxDecisions and MaxStateBytes in a few days.
// Past that the node is at MaxDecisions and MaxStateBytes in a few days, and the
// decision list's own cap refuses the next question — a decision is one the
// node does not already carry, so the fold's own write is no help here — which
// leaves the pause that raised the question unable to record its next one. That
// is the failure decide's dropStaleCallRecords answers the same way for the call
// ledger's records (internal/orchestrator/decide/bounds.go, "a record per call
// would fill the document").
//
// What it drops is inert by construction: BreakerOpen skips a workspace
// question past its window, so the pause, the plan and every count read the
// same state with or without it. It is called where the next question is
// raised, which is the only moment one of these appears, and it leaves a
// question a person has answered alone — that one is the record of what was
// asked and what came back, and it takes a person's answer to make another.
func dropLapsedWorkspaceQuestions(s State, now time.Time) State {
	lapsed := func(d Decision) bool {
		return !d.Resolved() && strings.HasPrefix(d.ID, WorkspaceDecisionID+"-") &&
			!now.Before(d.At.Add(WorkspacePauseWindow))
	}
	any := false
	for _, d := range s.Decisions {
		if lapsed(d) {
			any = true
			break
		}
	}
	if !any {
		return s
	}
	s = s.Clone()
	kept := make([]Decision, 0, len(s.Decisions))
	for _, d := range s.Decisions {
		if lapsed(d) {
			continue
		}
		kept = append(kept, d)
	}
	s.Decisions = kept
	return s
}

// WorkspaceDecision is the question a workspace's refusal raises, for the tick
// to commit with the rest of its patch, and false when there is none to raise:
// the node already carries an unanswered pause (see BreakerOpen), and a cycle
// that has one to ask has nothing to add to it.
//
// It is raised on the cycle the refusal landed (D2022 (a)): a run the
// workspace's credentials service refused is a run no other item will fare
// better on, so the daemon stops starting work into the same refusal at once.
//
// reason is which of the workspace's refusals the run's record named
// (gateway's WorkspaceRefusals), and it is in the question because the person
// reading it is the one who decides what to do about it. The question also says
// when the pause lifts: it is not a person's alone to end
// (WorkspacePauseWindow, and the why).
func WorkspaceDecision(s State, now time.Time, reason string) (Op, bool) {
	if BreakerOpen(s, now) {
		return Op{}, false
	}
	return Op{Op: OpDecisionAdd, Decision: &DecisionOp{
		ID: WorkspaceDecisionID + "-" + now.UTC().Format("20060102T150405Z"),
		Question: fmt.Sprintf("The workspace refused a run this orchestrator started (%s), so it has stopped starting work rather than spend more attempts into the same refusal. What should it do? The pause lifts itself at %s, and answering this ends it sooner.",
			reason, now.Add(WorkspacePauseWindow).UTC().Format(time.RFC3339)),
		WaitingOn: OnPerson,
	}}, true
}
