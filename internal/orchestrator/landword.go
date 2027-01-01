package orchestrator

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// LandOp is a person's word to land an item's pull request at one head.
type LandOp struct {
	ID      string `json:"id"`
	HeadSHA string `json:"head_sha"`
}

// applyLand stores the word. It merges code under the manual policy, so it is
// the one op a session may not send for its person: whoever drives an agent has
// the same credentials as the agent, and only the class tells them apart.
func applyLand(s *State, op LandOp, a Actor) error {
	if a.Class != Person {
		return fmt.Errorf("%w: only a person says when a pull request lands, in their own terminal", ErrActorNotAllowed)
	}
	if a.Name == "" {
		return fmt.Errorf("%w: a word to land names the person who gave it", ErrInvalid)
	}
	if s.SchemaVersion < 10 {
		return fmt.Errorf("%w: the word to land needs version 10: run `fugaro update`", ErrSchemaVersion)
	}
	i, ok := s.indexOf(op.ID)
	if !ok {
		return fmt.Errorf("%w: no work item %q", ErrNotFound, safetext.OneLine(op.ID))
	}
	w := &s.WorkItems[i]
	if w.Phase != PhaseReview {
		return fmt.Errorf("%w: %q is %s, and only an item in review lands", ErrInvalid, safetext.OneLine(w.ID), w.Phase)
	}
	w.Land = &LandWord{By: cleanLine(a.Name, MaxActorNameRunes), At: stamp(a.Now), HeadSHA: op.HeadSHA}
	return nil
}

// LandRunID is the run LandFacts are read for: the one whose work would land, or
// the item's own where no intent names one.
func LandRunID(s State, w WorkItem) string {
	if run := landRun(s, w.ID).RunID; run != "" {
		return run
	}
	return w.RunID
}

// LandOutlook is the daemon's own gate for a reader outside it. The daemon reads
// everything again before it merges.
func LandOutlook(f LandFacts) (LandVerdict, string) {
	w, _ := f.State.Item(f.ItemID)
	return new(cycle).landGate(f, w)
}
