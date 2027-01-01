package orchestrator

import (
	"slices"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// maxInfraRetries is how often an infrastructure failure is run again before a
// person is asked.
const maxInfraRetries = 2

// landingByItself are the landing policies that let the judge offer a landing.
// Anything else, unset and unreadable included, reads as manual (D4980).
var landingByItself = []string{"in-job", "signed-sensitive", "signed-all"}

// landsByHand reports whether p lands nothing without a person's word. The
// default is the caller's to fill in, who knows that the policy was read.
func landsByHand(p projectpolicy.LandingPolicy) bool {
	return !slices.Contains(landingByItself, string(p))
}

// RunsAgain reports whether class is an infrastructure failure, which the same
// run again may not meet.
func RunsAgain(class failure.Class) bool {
	return slices.Contains([]failure.Class{failure.StageErrorUnexplained, failure.TransportFailed, failure.StageNoResult, failure.Crash,
		failure.PreflightFailed, failure.GitProviderError, failure.InfraError}, class)
}

// Situation is what the daemon knows about a stalled item. A nil or empty
// member is unknown, and unknown never adds a move.
type Situation struct {
	// Class is why the last run did not succeed, "" where it did. A record that
	// cannot be read is failure.Unclassified, never "".
	Class failure.Class
	HasPR *bool
	// Ready and Conflict are about the pull request. Ready is what its run left: a
	// draft a person made of it since is for the landing gates to ask about.
	Ready, Conflict bool
	// ChecksFail and ReviewRefused are what a ready pull request is reworked for:
	// a check that failed, and a signed review that does not ship.
	ChecksFail, ReviewRefused bool
	// RebaseFailed says a rebase under this approval did not end well.
	RebaseFailed bool
	// TestsPassed, NoOpenBlocker and NoSecurityPath are about its head.
	// NoOpenBlocker is no open high correctness or security finding.
	TestsPassed, NoOpenBlocker, NoSecurityPath bool
	LandingPolicy                              string
	// CapReached is a spent budget; RunsLeft is what is left of the task's limit.
	CapReached   *bool
	RunsLeft     *int
	InfraRetries *int
	// Strengths holds the catalog's engines that have one, and Engine is the
	// last run's, "" for none.
	Strengths map[string]int
	Engine    string
	// ReworkedSame and RestartedSame say that move already ran on Engine.
	ReworkedSame, RestartedSame, WasSplit *bool
	// ReworkedReady says a ready pull request was reworked under this approval. A
	// second time is a person's to ask for: a flaky check or a broken base would
	// spend every run.
	ReworkedReady *bool
	SplitFrom     string
	Footprint     []string
}

// Moves answers what may happen to the item next (D4972). With judge false the
// one offer is taken as it is; with judge true the judge picks from the list,
// which always ends in ask_person. A move never changes the item's rigor.
func Moves(s Situation) (offers []runstore.MoveOffer, judge bool) {
	only := func(m runstore.MoveName, engines ...runstore.EngineStep) ([]runstore.MoveOffer, bool) {
		return []runstore.MoveOffer{{Move: m, Engines: engines}}, false
	}
	person := func() ([]runstore.MoveOffer, bool) { return only(runstore.MoveAskPerson) }
	hasPR := s.HasPR != nil && *s.HasPR
	canRun := s.CapReached != nil && !*s.CapReached && s.RunsLeft != nil && *s.RunsLeft > 0
	_, higher := escalation.PickEngine(s.Strengths, s.Engine, escalation.Next)

	props, known := failure.PropertiesOf(s.Class)
	switch {
	case s.Class != "" && (!known || s.Class == failure.Unclassified):
		return person()
	// A budget, credential or policy stop, a person's cancel, or what only a change
	// to the repository mends: only a person lifts it.
	case props.Kind == failure.KindBudget,
		slices.Contains([]failure.Class{failure.HaltedCredential, failure.NoCredential, failure.NoClaudeToken,
			failure.HaltedKillSwitch, failure.ProviderAuthRefused,
			failure.Cancelled, failure.Environment, failure.ConfigInvalid}, s.Class):
		return person()
	case s.Conflict && !(s.RebaseFailed && hasPR && !RunsAgain(s.Class)):
		if hasPR && canRun && (!s.RebaseFailed || s.InfraRetries != nil && *s.InfraRetries < maxInfraRetries) {
			return only(runstore.MoveRebase)
		}
		return person()
	// A stage timeout is the work's failure, so it is not in this list. An
	// unexplained stage error may be a spent allowance, which no engine mends (R4).
	case RunsAgain(s.Class):
		if canRun && s.InfraRetries != nil && *s.InfraRetries < maxInfraRetries {
			return only(runstore.MoveRetry, runstore.EngineSame)
		}
		return person()
	case s.Ready && hasPR && !s.Conflict && !s.ChecksFail && !s.ReviewRefused:
		return only(runstore.MoveLand)
	case s.HasPR != nil && !*s.HasPR && s.Class != "" && canRun:
		if higher {
			return only(runstore.MoveRestart, runstore.EngineHigher)
		}
		return only(runstore.MoveRestart, runstore.EngineSame)
	case !hasPR:
		return person()
	case s.CapReached != nil && *s.CapReached, s.RunsLeft != nil && *s.RunsLeft <= 0:
		return person()
	case s.Ready:
		if !canRun || s.ReworkedReady == nil || *s.ReworkedReady {
			return person()
		}
		rework := runstore.MoveOffer{Move: runstore.MoveRework, Engines: []runstore.EngineStep{runstore.EngineSame}}
		if higher {
			rework.Engines = append(rework.Engines, runstore.EngineHigher)
		}
		return []runstore.MoveOffer{rework, {Move: runstore.MoveAskPerson}}, true
	}

	if !s.Conflict && s.TestsPassed && s.NoOpenBlocker && s.NoSecurityPath && slices.Contains(landingByItself, s.LandingPolicy) {
		offers = append(offers, runstore.MoveOffer{Move: runstore.MoveLand})
	}
	if canRun {
		for _, m := range []struct {
			move  runstore.MoveName
			spent *bool
		}{{runstore.MoveRework, s.ReworkedSame}, {runstore.MoveRestart, s.RestartedSame}} {
			var engines []runstore.EngineStep
			if m.spent != nil && !*m.spent {
				engines = append(engines, runstore.EngineSame)
			}
			if higher {
				engines = append(engines, runstore.EngineHigher)
			}
			if len(engines) > 0 {
				offers = append(offers, runstore.MoveOffer{Move: m.move, Engines: engines})
			}
		}
		// Each piece needs a run of its own.
		if *s.RunsLeft >= runstore.MinMovePieces && s.SplitFrom == "" && s.WasSplit != nil && !*s.WasSplit && len(s.Footprint) > 0 {
			offers = append(offers, runstore.MoveOffer{Move: runstore.MoveSplit})
		}
	}
	// A judge run for a list of one would buy nothing.
	judge = len(offers) > 0
	return append(offers, runstore.MoveOffer{Move: runstore.MoveAskPerson}), judge
}
